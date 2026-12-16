/*
Copyright 2026 The Fluid Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package discovery

import (
	"sort"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// runtimeObjects maps the lower-cased singular name reported by the API discovery endpoint
// (i.e. spec.names.singular of the CRD) to an empty runtime object, so that a discovered
// resource can be turned into something an informer can be registered for.
var runtimeObjects = map[string]func() client.Object{
	"alluxioruntime":  func() client.Object { return &datav1alpha1.AlluxioRuntime{} },
	"cacheruntime":    func() client.Object { return &datav1alpha1.CacheRuntime{} },
	"efcruntime":      func() client.Object { return &datav1alpha1.EFCRuntime{} },
	"jindoruntime":    func() client.Object { return &datav1alpha1.JindoRuntime{} },
	"juicefsruntime":  func() client.Object { return &datav1alpha1.JuiceFSRuntime{} },
	"thinruntime":     func() client.Object { return &datav1alpha1.ThinRuntime{} },
	"vineyardruntime": func() client.Object { return &datav1alpha1.VineyardRuntime{} },
}

// InstalledRuntimeObjects returns one empty object per Fluid runtime CRD that discovery
// reported as installed in the cluster, and logs the runtime CRDs it skipped.
//
// The skipped ones matter because an informer can only be registered for a kind the API
// server serves: controller-runtime resolves the REST mapping while registering, so a
// missing CRD fails with "no matches for kind" instead of being ignored.
func (discovery fluidDiscovery) InstalledRuntimeObjects(log logr.Logger) []client.Object {
	// Sort for stable logs and deterministic informer registration order.
	resources := make([]string, 0, len(runtimeObjects))
	for resource := range runtimeObjects {
		resources = append(resources, resource)
	}
	sort.Strings(resources)

	objects := make([]client.Object, 0, len(resources))
	skipped := make([]string, 0, len(resources))
	for _, resource := range resources {
		if !discovery.ResourceEnabled(resource) {
			skipped = append(skipped, resource)
			continue
		}
		objects = append(objects, runtimeObjects[resource]())
	}

	if len(skipped) > 0 {
		log.Info("Fluid runtime CRDs are not installed, skip pre-registering their informers",
			"resources", skipped)
	}

	return objects
}
