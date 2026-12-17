package discovery

import (
	"reflect"
	"testing"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestInstalledRuntimeObjects(t *testing.T) {
	for _, tt := range []struct {
		name       string
		discovered fluidDiscovery
		want       []client.Object
	}{
		{
			name: "some runtimes installed",
			discovered: fluidDiscovery{
				"thinruntime": true, "alluxioruntime": true, "jindoruntime": false,
				"dataset": true, "unknownruntime": true,
			},
			want: []client.Object{&datav1alpha1.AlluxioRuntime{}, &datav1alpha1.ThinRuntime{}},
		},
		{
			name:       "no runtimes installed",
			discovered: fluidDiscovery{"dataset": true},
			want:       []client.Object{},
		},
		{
			name: "all runtimes installed",
			discovered: fluidDiscovery{
				"alluxioruntime": true, "cacheruntime": true, "efcruntime": true,
				"jindoruntime": true, "juicefsruntime": true, "thinruntime": true, "vineyardruntime": true,
			},
			want: []client.Object{
				&datav1alpha1.AlluxioRuntime{}, &datav1alpha1.CacheRuntime{}, &datav1alpha1.EFCRuntime{},
				&datav1alpha1.JindoRuntime{}, &datav1alpha1.JuiceFSRuntime{}, &datav1alpha1.ThinRuntime{}, &datav1alpha1.VineyardRuntime{},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.discovered.InstalledRuntimeObjects(logr.Discard()); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("discovered runtime objects = %v, want %v", got, tt.want)
			}
		})
	}
}
