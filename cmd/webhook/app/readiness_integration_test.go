package app

import (
	"context"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
	fluidwebhook "github.com/fluid-cloudnative/fluid/pkg/webhook"
	"github.com/go-logr/logr"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func TestWebhookReadinessAndAdmission(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		assets = "/usr/local/kubebuilder/bin"
	}
	if _, err := os.Stat(filepath.Join(assets, "kube-apiserver")); os.IsNotExist(err) {
		t.Skip("set KUBEBUILDER_ASSETS to run the webhook integration test")
	}
	crds := "../../../charts/fluid/fluid/crds"
	testenv := &envtest.Environment{
		BinaryAssetsDirectory: assets,
		CRDDirectoryPaths: []string{
			filepath.Join(crds, "data.fluid.io_datasets.yaml"),
			filepath.Join(crds, "data.fluid.io_alluxioruntimes.yaml"),
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := testenv.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := testenv.Stop(); err != nil {
			t.Error(err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}

	listStarted, releaseList := make(chan struct{}), make(chan struct{})
	var firstList sync.Once
	cacheCfg := rest.CopyConfig(cfg)
	cacheCfg.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/apis/"+datav1alpha1.GroupVersion.String()+"/alluxioruntimes" &&
				req.URL.Query().Get("watch") != "true" {
				firstList.Do(func() { close(listStarted) })
				select {
				case <-releaseList:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return next.RoundTrip(req)
		})
	})
	informers, err := cache.New(cacheCfg, cache.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	cacheReady, err := registerWebhookInformers(ctx, informers, []client.Object{&datav1alpha1.AlluxioRuntime{}})
	if err != nil {
		t.Fatal(err)
	}

	var admissionObserved atomic.Bool
	admissionServer := httptest.NewTLSServer(&admission.Webhook{
		Handler: admission.HandlerFunc(func(ctx context.Context, _ admission.Request) admission.Response {
			var runtimes datav1alpha1.AlluxioRuntimeList
			if err := informers.List(ctx, &runtimes); err != nil {
				return admission.Errored(http.StatusInternalServerError, err)
			}
			admissionObserved.Store(true)
			return admission.Allowed("runtime cache is usable")
		}),
	})
	t.Cleanup(admissionServer.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: admissionServer.Certificate().Raw})
	deny, sideEffects := admissionregistrationv1.Fail, admissionregistrationv1.SideEffectClassNone
	configuration := &admissionregistrationv1.MutatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: common.WebhookName},
		Webhooks: []admissionregistrationv1.MutatingWebhook{{
			Name:         "readiness-test.fluid.io",
			ClientConfig: admissionregistrationv1.WebhookClientConfig{URL: &admissionServer.URL, CABundle: []byte("\n")},
			Rules: []admissionregistrationv1.RuleWithOperations{{
				Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Create},
				Rule: admissionregistrationv1.Rule{
					APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"pods"},
				},
			}},
			ObjectSelector:          &metav1.LabelSelector{MatchLabels: map[string]string{"fluid.io/readiness-test": "true"}},
			AdmissionReviewVersions: []string{"v1"},
			FailurePolicy:           &deny,
			SideEffects:             &sideEffects,
		}},
	}
	if err := apiClient.Create(ctx, configuration); err != nil {
		t.Fatal(err)
	}

	cacheDone := make(chan error, 1)
	go func() { cacheDone <- informers.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-cacheDone; err != nil {
			t.Error(err)
		}
	})
	readyServer := httptest.NewServer(http.StripPrefix("/readyz", &healthz.Handler{Checks: map[string]healthz.Checker{
		"cache-sync": cacheReady,
		"ca-bundle":  webhookCABundleReady(informers, cacheReady, ca),
	}}))
	t.Cleanup(readyServer.Close)
	readyServer.Client().Timeout = 3 * time.Second
	probe := func(want int) {
		t.Helper()
		res, err := readyServer.Client().Get(readyServer.URL + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("/readyz = %d, want %d", res.StatusCode, want)
		}
	}

	select {
	case <-listStarted:
	case <-ctx.Done():
		t.Fatal("Runtime LIST never started")
	}
	if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
		err := cacheReady(nil)
		return err != nil && strings.Contains(err.Error(), "AlluxioRuntime"), nil
	}); err != nil {
		t.Fatalf("readiness did not report the delayed Runtime informer: %v", err)
	}
	probe(http.StatusInternalServerError)
	close(releaseList)
	if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
		return cacheReady(nil) == nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	key := admissionregistrationv1.Resource("mutatingwebhookconfigurations")
	failedPatch := &denyCABundlePatch{Client: apiClient, err: apierrors.NewForbidden(key, common.WebhookName, errors.New("patch denied"))}
	if err := fluidwebhook.NewCertificateBuilder(failedPatch, logr.Discard()).PatchCABundle(common.WebhookName, ca); !apierrors.IsForbidden(err) {
		t.Fatalf("CA patch error = %v, want Forbidden", err)
	}
	probe(http.StatusInternalServerError)

	dryRunPod := func() error {
		return apiClient.Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "readiness-test", Namespace: "default", Labels: map[string]string{"fluid.io/readiness-test": "true"}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "example.invalid/app"}}},
		}, client.DryRunAll)
	}
	if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
		err := dryRunPod()
		return err != nil && strings.Contains(err.Error(), "unable to parse bytes as PEM block"), nil
	}); err != nil {
		t.Fatalf("apiserver did not reject admission with an invalid CA bundle: %v", err)
	}

	if err := fluidwebhook.NewCertificateBuilder(apiClient, logr.Discard()).PatchCABundle(common.WebhookName, ca); err != nil {
		t.Fatal(err)
	}
	checkCA := webhookCABundleReady(informers, cacheReady, ca)
	if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
		return checkCA(httptest.NewRequest(http.MethodGet, "/readyz", nil)) == nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	probe(http.StatusOK)
	if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
		return dryRunPod() == nil && admissionObserved.Load(), nil
	}); err != nil {
		t.Fatalf("apiserver did not admit a Pod after the CA bundle was corrected: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type denyCABundlePatch struct {
	client.Client
	err error
}

func (c *denyCABundlePatch) Patch(context.Context, client.Object, client.Patch, ...client.PatchOption) error {
	return c.err
}
