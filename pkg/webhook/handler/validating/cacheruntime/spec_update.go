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

// Package cacheruntime validates CacheRuntime admission requests.
package cacheruntime

import (
	"reflect"
	"strings"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// UpdatableFieldsHint names the spec fields that are synced to the running
// components in place. It is appended to every rejection so the user learns
// the rule, not only the field that broke it.
const UpdatableFieldsHint = "only master/worker replicas, resources, runtimeVersion.image and runtimeVersion.imageTag can be updated in place"

// ValidateSpecUpdate returns an error for every spec field that differs between
// oldSpec and newSpec and cannot take effect on a running CacheRuntime.
//
// The CacheRuntime controller syncs only the replicas, resources, image and
// imageTag of the master and worker to their workloads (see
// AdvancedStatefulSetManager.SyncComponentSpec). The client is a DaemonSet and
// is never synced. Every other field is read once, when the component is
// created, so a later change would be accepted by the API server and then
// silently ignored, or, for tieredStore, applied halfway: the ConfigMap quota
// follows the spec while the tmpfs sizeLimit keeps its creation-time value.
//
// The check fails closed: the synced fields are cleared and every other field
// is compared, so a field added to the spec later is immutable until it is
// listed in withoutSyncedFields.
//
// Only the spec is compared, so the controller's own writes to metadata and
// status are never affected.
func ValidateSpecUpdate(oldSpec, newSpec *datav1alpha1.CacheRuntimeSpec) field.ErrorList {
	oldSpec = withoutSyncedFields(withCRDDefaults(oldSpec))
	newSpec = withoutSyncedFields(withCRDDefaults(newSpec))
	return diffFields(field.NewPath("spec"), reflect.ValueOf(*oldSpec), reflect.ValueOf(*newSpec))
}

// withoutSyncedFields returns spec with every field the controller syncs in
// place cleared, so that a change to one of them is not reported.
func withoutSyncedFields(spec *datav1alpha1.CacheRuntimeSpec) *datav1alpha1.CacheRuntimeSpec {
	for _, synced := range []struct {
		replicas *int32
		common   *datav1alpha1.RuntimeComponentCommonSpec
	}{
		{&spec.Master.Replicas, &spec.Master.RuntimeComponentCommonSpec},
		{&spec.Worker.Replicas, &spec.Worker.RuntimeComponentCommonSpec},
	} {
		*synced.replicas = 0
		synced.common.Resources = corev1.ResourceRequirements{}
		// imagePullPolicy is not synced (see updateImage), so it stays.
		synced.common.RuntimeVersion.Image = ""
		synced.common.RuntimeVersion.ImageTag = ""
	}
	return spec
}

// descendInto lists the struct types whose fields are reported one by one.
// Any other field, a struct or not, is compared and reported as a whole.
var descendInto = map[reflect.Type]bool{
	reflect.TypeOf(datav1alpha1.CacheRuntimeSpec{}):           true,
	reflect.TypeOf(datav1alpha1.CacheRuntimeMasterSpec{}):     true,
	reflect.TypeOf(datav1alpha1.CacheRuntimeWorkerSpec{}):     true,
	reflect.TypeOf(datav1alpha1.CacheRuntimeClientSpec{}):     true,
	reflect.TypeOf(datav1alpha1.RuntimeComponentCommonSpec{}): true,
	// image and imageTag of the master and worker are synced, so a rejection
	// must name the sub-field, such as imagePullPolicy, that is not.
	reflect.TypeOf(datav1alpha1.VersionSpec{}): true,
}

// diffFields reports every field of the structs oldValue and newValue that
// differs. Every field is visited, so none can be skipped by omission.
// The comparison is semantic: a nil and an empty list are the same field value
// after a round trip through the API server, and 2Gi equals 2048Mi.
func diffFields(path *field.Path, oldValue, newValue reflect.Value) field.ErrorList {
	var errs field.ErrorList
	for i := 0; i < oldValue.NumField(); i++ {
		f := oldValue.Type().Field(i)
		oldField, newField := oldValue.Field(i), newValue.Field(i)

		childPath := path
		if !f.Anonymous {
			childPath = path.Child(jsonName(f))
		}
		if descendInto[f.Type] {
			errs = append(errs, diffFields(childPath, oldField, newField)...)
			continue
		}
		if !equality.Semantic.DeepEqual(oldField.Interface(), newField.Interface()) {
			errs = append(errs, field.Forbidden(childPath, apivalidation.FieldImmutableErrorMsg))
		}
	}
	return errs
}

// jsonName returns the name of f in the API, as its json tag gives it.
func jsonName(f reflect.StructField) string {
	if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" {
		return name
	}
	return f.Name
}

// withCRDDefaults returns a copy of spec with the +kubebuilder: default values
// applied to every field whose zero value means "unset" and that every reader
// treats as the default.
func withCRDDefaults(spec *datav1alpha1.CacheRuntimeSpec) *datav1alpha1.CacheRuntimeSpec {
	spec = spec.DeepCopy()
	if spec.Client.CleanPolicy == "" {
		// SetupFuseCleanPolicy reads "" as OnRuntimeDeleted as well.
		spec.Client.CleanPolicy = datav1alpha1.OnRuntimeDeletedCleanPolicy
	}
	return spec
}
