package app

import (
	"context"
	"fmt"
	"net/http"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
)

// registerWebhookInformers must run before the manager starts so that its cache
// starts list/watch for every resource read by admission handlers, even before
// the first admission request. ByObject alone does not create informers.
func registerWebhookInformers(ctx context.Context, c cache.Informers) (healthz.Checker, error) {
	resources := []struct {
		object   client.Object
		optional bool
	}{
		{object: &corev1.PersistentVolumeClaim{}},
		{object: &corev1.PersistentVolume{}},
		{object: &corev1.ConfigMap{}},
		{object: &appsv1.DaemonSet{}},
		{object: &datav1alpha1.Dataset{}},
		{object: &admissionregistrationv1.MutatingWebhookConfiguration{}},
		{object: &datav1alpha1.AlluxioRuntime{}, optional: true},
		{object: &datav1alpha1.JindoRuntime{}, optional: true},
		{object: &datav1alpha1.JuiceFSRuntime{}, optional: true},
		{object: &datav1alpha1.ThinRuntime{}, optional: true},
		{object: &datav1alpha1.EFCRuntime{}, optional: true},
		{object: &datav1alpha1.VineyardRuntime{}, optional: true},
		{object: &datav1alpha1.CacheRuntime{}, optional: true},
	}
	type namedInformer struct {
		name     string
		informer cache.Informer
	}
	informers := make([]namedInformer, 0, len(resources))
	for _, resource := range resources {
		informer, err := c.GetInformer(ctx, resource.object, cache.BlockUntilSynced(false))
		if err != nil {
			if resource.optional && meta.IsNoMatchError(err) {
				setupLog.Info("skip webhook informer for uninstalled runtime CRD", "resource", fmt.Sprintf("%T", resource.object))
				continue
			}
			return nil, fmt.Errorf("register informer for %T: %w", resource.object, err)
		}
		informers = append(informers, namedInformer{fmt.Sprintf("%T", resource.object), informer})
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
