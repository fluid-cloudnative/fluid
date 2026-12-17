package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
)

func TestWebhookReadinessWaitsForConfigMapInformer(t *testing.T) {
	c := &startupInformers{configMap: &startupInformer{}}
	ready, err := registerWebhookInformers(context.Background(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ready(nil); err == nil {
		t.Fatal("readiness passed before the ConfigMap informer synced")
	}
	c.configMap.synced = true
	if err := ready(nil); err != nil {
		t.Fatalf("readiness failed after all startup informers synced: %v", err)
	}
}

func TestWebhookRegistersOnlyInstalledRuntimeInformers(t *testing.T) {
	c := &startupInformers{
		configMap: &startupInformer{synced: true},
		runtime:   &startupInformer{},
	}

	// Only alluxioruntime is installed in the cluster, so that is the only runtime
	// informer the webhook may register.
	ready, err := registerWebhookInformers(context.Background(), c, []client.Object{
		&datav1alpha1.AlluxioRuntime{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ready(nil); err == nil || !strings.Contains(err.Error(), "AlluxioRuntime") {
		t.Fatalf("readiness with a pending Runtime informer = %v", err)
	}
	c.runtime.synced = true
	if err := ready(nil); err != nil {
		t.Fatalf("readiness failed after all startup informers synced: %v", err)
	}

	var registeredRuntimes []string
	for _, object := range c.registered {
		if _, ok := object.(*datav1alpha1.Dataset); ok {
			continue
		}
		if _, ok := object.(*datav1alpha1.AlluxioRuntime); ok {
			registeredRuntimes = append(registeredRuntimes, fmt.Sprintf("%T", object))
		}
	}
	if len(registeredRuntimes) != 1 {
		t.Fatalf("registered runtime informers are %v, want exactly one AlluxioRuntime", registeredRuntimes)
	}
}

func TestRegisterWebhookInformersReportsRegistrationError(t *testing.T) {
	registrationErr := errors.New("REST mapping unavailable")
	c := &startupInformers{err: registrationErr}
	if _, err := registerWebhookInformers(context.Background(), c, nil); !errors.Is(err, registrationErr) {
		t.Fatalf("registration error = %v, want wrapped %v", err, registrationErr)
	}
}

func TestWebhookCABundleReady(t *testing.T) {
	ca := []byte("expected CA")
	for _, tt := range []struct {
		name    string
		bundles [][]byte
		missing bool
		wantErr string
	}{
		{name: "matching", bundles: [][]byte{ca, ca}},
		{name: "second bundle differs", bundles: [][]byte{ca, []byte("placeholder")}, wantErr: "webhook-1"},
		{name: "empty bundle", bundles: [][]byte{nil}, wantErr: "webhook-0"},
		{name: "no webhooks", wantErr: "no webhook entries"},
		{name: "configuration missing", missing: true, wantErr: "not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(scheme)
			if !tt.missing {
				configuration := &admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: common.WebhookName},
				}
				for i, bundle := range tt.bundles {
					configuration.Webhooks = append(configuration.Webhooks, admissionregistrationv1.MutatingWebhook{
						Name:         fmt.Sprintf("webhook-%d", i),
						ClientConfig: admissionregistrationv1.WebhookClientConfig{CABundle: bundle},
					})
				}
				builder.WithObjects(configuration)
			}
			check := webhookCABundleReady(builder.Build(), func(*http.Request) error { return nil }, ca)
			err := check(httptest.NewRequest("GET", "/readyz", nil))
			if tt.wantErr == "" && err != nil {
				t.Fatalf("readiness failed: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("readiness error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

type startupInformers struct {
	cache.Informers
	configMap  *startupInformer
	runtime    *startupInformer
	registered []client.Object
	err        error
}

func (c *startupInformers) GetInformer(_ context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error) {
	var options cache.InformerGetOptions
	for _, opt := range opts {
		opt(&options)
	}
	if options.BlockUntilSynced == nil || *options.BlockUntilSynced {
		return nil, fmt.Errorf("registration must not wait for %T to sync", obj)
	}
	if c.err != nil {
		return nil, c.err
	}
	c.registered = append(c.registered, obj)
	if _, ok := obj.(*corev1.ConfigMap); ok {
		return c.configMap, nil
	}
	if _, ok := obj.(*datav1alpha1.AlluxioRuntime); ok {
		return c.runtime, nil
	}
	return &startupInformer{synced: true}, nil
}

type startupInformer struct {
	cache.Informer
	synced bool
}

func (i *startupInformer) HasSynced() bool { return i.synced }
