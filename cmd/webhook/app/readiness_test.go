package app

import (
	"context"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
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
	c := &startupInformers{configMap: &startupInformer{synced: true}}

	// Only alluxioruntime is installed in the cluster, so that is the only runtime
	// informer the webhook may register.
	ready, err := registerWebhookInformers(context.Background(), c, []client.Object{
		&datav1alpha1.AlluxioRuntime{},
	})
	if err != nil {
		t.Fatal(err)
	}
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

type startupInformers struct {
	cache.Informers
	configMap  *startupInformer
	registered []client.Object
}

func (c *startupInformers) GetInformer(_ context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error) {
	var options cache.InformerGetOptions
	for _, opt := range opts {
		opt(&options)
	}
	if options.BlockUntilSynced == nil || *options.BlockUntilSynced {
		return nil, fmt.Errorf("registration must not wait for %T to sync", obj)
	}
	c.registered = append(c.registered, obj)
	if _, ok := obj.(*corev1.ConfigMap); ok {
		return c.configMap, nil
	}
	return &startupInformer{synced: true}, nil
}

type startupInformer struct {
	cache.Informer
	synced bool
}

func (i *startupInformer) HasSynced() bool { return i.synced }
