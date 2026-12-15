package app

import (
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
)

// registerWebhookInformers must run before the manager starts so that its cache
// starts list/watch for required resources before the first admission request.
// Runtime informers are created on demand and do not gate startup readiness.
func registerWebhookInformers(ctx context.Context, c cache.Informers) (healthz.Checker, error) {
	resources := []client.Object{
		&corev1.PersistentVolumeClaim{},
		&corev1.PersistentVolume{},
		&corev1.ConfigMap{},
		&appsv1.DaemonSet{},
		&datav1alpha1.Dataset{},
		&admissionregistrationv1.MutatingWebhookConfiguration{},
	}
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
