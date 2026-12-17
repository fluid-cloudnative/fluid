package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
)

// registerWebhookInformers must run before the manager starts so that its cache
// starts the required informers concurrently during startup.
// runtimeObjects carries the informers that may only be registered when their CRD is
// installed (see discovery.InstalledRuntimeObjects); core resources are always required.
func registerWebhookInformers(ctx context.Context, c cache.Informers, runtimeObjects []client.Object) (healthz.Checker, error) {
	resources := []client.Object{
		&corev1.PersistentVolumeClaim{},
		&corev1.PersistentVolume{},
		&corev1.ConfigMap{},
		&appsv1.DaemonSet{},
		&datav1alpha1.Dataset{},
		&admissionregistrationv1.MutatingWebhookConfiguration{},
	}
	resources = append(resources, runtimeObjects...)
	type namedInformer struct {
		name     string
		informer cache.Informer
	}
	informers := make([]namedInformer, 0, len(resources))
	for _, resource := range resources {
		informer, err := c.GetInformer(ctx, resource, cache.BlockUntilSynced(false))
		if err != nil {
			return nil, fmt.Errorf("register informer for %T: %w", resource, err)
		}
		informers = append(informers, namedInformer{fmt.Sprintf("%T", resource), informer})
	}

	// Check only the already-registered informers. Waiting for cache sync inside
	// a probe would block its HTTP handler during initialization or API failures.
	return func(_ *http.Request) error {
		for _, entry := range informers {
			if !entry.informer.HasSynced() {
				return fmt.Errorf("webhook informer for %s has not synced", entry.name)
			}
		}
		return nil
	}, nil
}

func webhookCABundleReady(reader client.Reader, cacheReady healthz.Checker, expected []byte) healthz.Checker {
	return func(req *http.Request) error {
		// A cached Get can wait for initial sync. Keep the probe non-blocking
		// until the informer cache is ready.
		if err := cacheReady(req); err != nil {
			return err
		}
		var configuration admissionregistrationv1.MutatingWebhookConfiguration
		if err := reader.Get(req.Context(), client.ObjectKey{Name: common.WebhookName}, &configuration); err != nil {
			return fmt.Errorf("read webhook configuration for CA readiness: %w", err)
		}
		if len(configuration.Webhooks) == 0 {
			return fmt.Errorf("no webhook entries in configuration %q", configuration.Name)
		}
		for _, webhook := range configuration.Webhooks {
			if !bytes.Equal(webhook.ClientConfig.CABundle, expected) {
				return fmt.Errorf("CA bundle for webhook %q does not match the serving certificate CA", webhook.Name)
			}
		}
		return nil
	}
}
