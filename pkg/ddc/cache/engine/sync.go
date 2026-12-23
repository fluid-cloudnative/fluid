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

package engine

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/ddc/cache/component"
	cruntime "github.com/fluid-cloudnative/fluid/pkg/runtime"
	"github.com/fluid-cloudnative/fluid/pkg/utils"
	"github.com/fluid-cloudnative/fluid/pkg/utils/dataset/lifecycle"
	"github.com/fluid-cloudnative/fluid/pkg/utils/kubeclient"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

func (e *CacheEngine) Sync(ctx cruntime.ReconcileRequestContext) (err error) {
	// permitSyncEngineStatus avoids frequent rpcs with engines with rate limited retries
	permitSyncEngineStatus := e.permitSync()
	if permitSyncEngineStatus {
		defer e.setTimeOfLastSync()
	}

	defer utils.TimeTrack(time.Now(), "CacheEngine.Sync", "ctx", ctx)

	runtime, err := e.getRuntime()
	if err != nil {
		return err
	}
	// The class is read once, from the snapshot the runtime is bound to, and passed down so
	// every step of this sync sees the same class.
	runtimeClass, err := e.getBoundRuntimeClass(ctx, runtime)
	if err != nil {
		return err
	}

	err = e.syncRuntimeValueConfigMap(ctx, runtime, runtimeClass)
	if err != nil {
		return err
	}

	// handle ufs change - support dynamic mount updates
	err = e.UpdateOnUFSChange(runtime, runtimeClass)
	if err != nil {
		e.Log.Error(err, "Failed to update UFS")
		return err
	}

	// Use lightweight getRuntimeStatusValue instead of full transform for status update
	statusValue, err := e.getRuntimeStatusValue(runtime, runtimeClass)
	if err != nil {
		return err
	}

	conflicts, tieredStoreCond, err := e.syncRuntimeSpecWithConditions(ctx, runtime, runtimeClass)
	if err != nil && len(conflicts) == 0 && tieredStoreCond == nil {
		// An incomplete pass without an observed condition cannot establish a new state.
		return err
	}
	var conds []*datav1alpha1.RuntimeCondition
	if err == nil || len(conflicts) > 0 {
		status := corev1.ConditionTrue
		reason := datav1alpha1.RuntimeResourcesSyncedReason
		message := "Resources are in sync for all enabled master and worker components."
		if len(conflicts) > 0 {
			status = corev1.ConditionFalse
			reason = common.RuntimeResourcesConflict
			message = strings.Join(conflicts, "\n")
		}
		resCond := utils.NewRuntimeCondition(datav1alpha1.RuntimeResourcesSynced, reason, message, status)
		conds = append(conds, &resCond)
	}
	if tieredStoreCond != nil {
		conds = append(conds, tieredStoreCond)
	}

	var runtimeReady bool
	if err == nil {
		runtimeReady, err = e.checkAndUpdateRuntimeStatus(ctx.Context, statusValue, conds...)
	}

	if err != nil {
		// A workload or readiness error prevented the combined write. Keep the
		// condition results already observed and return the reconciliation error.
		if statusErr := e.updateRuntimeConditions(ctx, conds...); statusErr != nil {
			return errors.Join(err, statusErr)
		}
		return err
	}
	if !runtimeReady {
		// update dataset status when runtime not ready
		err = e.UpdateDatasetStatus(datav1alpha1.FailedDatasetPhase, runtime, runtimeClass, permitSyncEngineStatus)
		if err != nil {
			return err
		}
	} else {
		dataset, getErr := utils.GetDataset(e.Client, e.name, e.namespace)
		if getErr != nil {
			return getErr
		}

		if dataset.Status.Phase == datav1alpha1.FailedDatasetPhase {
			// the runtime recovered from a previous outage but the dataset was left in Failed
			// phase because the phase is otherwise only restored to Bound by the mount flow,
			// which does not run on a normal reconcile. Restore it here, keeping the cache-states
			// exec behind the same sync limiter as syncDatasetCacheStates below.
			e.Log.Info("runtime is ready again, restoring dataset phase from Failed to Bound")
			err = e.UpdateDatasetStatus(datav1alpha1.BoundDatasetPhase, runtime, runtimeClass, permitSyncEngineStatus)
			if err != nil {
				return err
			}
		} else if permitSyncEngineStatus {
			// sync dataset cache states when runtime is ready and sync permitted
			e.Log.Info("sync dataset cache states")
			err = e.syncDatasetCacheStates(ctx, runtime, runtimeClass)
			if err != nil {
				return err
			}
		}
	}

	// add dataset related labels for worker nodes
	info, err := e.getRuntimeInfo()
	if err != nil {
		return err
	}
	err = lifecycle.SyncScheduleInfoToCacheNodes(info, e.Client)
	if err != nil {
		return err
	}

	return nil
}

func (e *CacheEngine) syncRuntimeValueConfigMap(ctx cruntime.ReconcileRequestContext, runtime *datav1alpha1.CacheRuntime,
	runtimeClass *datav1alpha1.CacheRuntimeClass) error {
	configMap, err := kubeclient.GetConfigmapByNameWithContext(ctx, e.Client, common.GetCacheRuntimeConfigConfigMapName(e.name), e.namespace)
	if err != nil {
		return err
	}
	data, err := e.generateRuntimeConfigData(ctx, runtime, runtimeClass)
	if err != nil {
		return err
	}

	var True = true
	owner := []metav1.OwnerReference{
		{
			APIVersion:         runtime.APIVersion,
			Kind:               runtime.Kind,
			Name:               runtime.Name,
			UID:                runtime.UID,
			Controller:         &True,
			BlockOwnerDeletion: &True,
		},
	}

	if configMap == nil {
		return kubeclient.CreateConfigMapWithOwnerWithContext(ctx, e.Client, common.GetCacheRuntimeConfigConfigMapName(e.name), e.namespace, data, owner)
	}

	configMapToUpdate := configMap.DeepCopy()
	configMapToUpdate.Data = data
	if !reflect.DeepEqual(configMapToUpdate, configMap) {
		err = kubeclient.UpdateConfigMapWithContext(ctx, e.Client, configMapToUpdate)
		if err != nil {
			return err
		}
	}

	return err
}
func getSyncRetryDuration() (d *time.Duration, err error) {
	if value, existed := os.LookupEnv(syncRetryDurationEnv); existed {
		duration, err := time.ParseDuration(value)
		if err != nil {
			return d, err
		}
		d = &duration
	}
	return
}

// setTimeOfLastSync updates the synchronization timestamp for the CacheEngine.
// This function sets the internal timeOfLastSync field to the current time and
// logs the updated time value for tracking purposes.
func (e *CacheEngine) setTimeOfLastSync() {
	e.timeOfLastSync = time.Now()
	e.Log.V(1).Info("Set timeOfLastSync", "timeOfLastSync", e.timeOfLastSync)
}
func (e *CacheEngine) permitSync() (permit bool) {
	if time.Since(e.timeOfLastSync) < e.syncRetryDuration {
		permit = false
	} else {
		permit = true
	}
	return
}

// syncRuntimeSpec is retained as a convenience wrapper for callers and existing tests
// that only inspect resource conflicts.
//
// syncRuntimeSpec syncs the replicas, image and resources the CacheRuntime declares to the master
// and worker AdvancedStatefulSets, resolved against runtimeClass, the class the runtime is bound
// to (see getBoundRuntimeClass). The AdvancedStatefulSet applies an image change in place,
// restarting the container, and recreates the Pods for a resources change. The client runs as a
// DaemonSet and is not synced after creation.
func (e *CacheEngine) syncRuntimeSpec(ctx cruntime.ReconcileRequestContext, runtime *datav1alpha1.CacheRuntime,
	runtimeClass *datav1alpha1.CacheRuntimeClass) ([]string, error) {
	conflicts, _, err := e.syncRuntimeSpecWithConditions(ctx, runtime, runtimeClass)
	return conflicts, err
}

func (e *CacheEngine) syncRuntimeSpecWithConditions(ctx cruntime.ReconcileRequestContext, runtime *datav1alpha1.CacheRuntime,
	runtimeClass *datav1alpha1.CacheRuntimeClass) ([]string, *datav1alpha1.RuntimeCondition, error) {
	e.Log.V(1).Info("start syncing runtime spec")
	defer func() {
		e.Log.V(1).Info("finished syncing runtime spec")
	}()

	// getRuntimeClass rejects a class without a topology, so this only guards direct callers;
	// like the transform path, a missing topology leaves no component to sync.
	if runtimeClass.Topology == nil {
		return nil, nil, nil
	}
	var conflictMessages []string
	var tieredStoreCond *datav1alpha1.RuntimeCondition
	// Sync Master component if enabled (supports in-place update via AdvancedStatefulSet)
	if runtimeClass.Topology.Master != nil && !runtime.Spec.Master.Disabled {
		masterIdentity := &common.ComponentIdentity{
			Name:      common.GetCacheComponentName(e.name, common.ComponentTypeMaster),
			Namespace: e.namespace,
		}
		manager := component.NewComponentHelper(common.ComponentTypeMaster, e.Client)
		podSpec, err := manager.GetPodSpec(ctx.Context, masterIdentity)
		if err != nil {
			e.Log.Error(err, "failed to read the master pod spec", "component", masterIdentity.Name)
			return conflictMessages, nil, err
		}
		masterTemplateImage := componentTemplateImage(runtimeClass.Topology.Master)
		e.reportIncompleteVersion(runtime, common.ComponentTypeMaster, runtime.Spec.Master.RuntimeVersion, masterTemplateImage)
		masterResources, conflictMessage := e.validDesiredResources(runtime, common.ComponentTypeMaster,
			desiredComponentResources(runtime.Spec.Master.Resources, runtimeClass.Topology.Master), podSpec)
		if conflictMessage != "" {
			conflictMessages = append(conflictMessages, conflictMessage)
		}
		masterSpec := component.ComponentSpec{
			Version:   desiredComponentVersion(runtime.Spec.Master.RuntimeVersion, masterTemplateImage),
			Resources: masterResources,
			Replicas:  &runtime.Spec.Master.Replicas,
		}
		if err := manager.SyncComponentSpec(ctx.Context, masterIdentity, masterSpec); err != nil {
			e.Log.Error(err, "failed to sync master component spec", "component", masterIdentity.Name)
			return conflictMessages, nil, err
		}
	}

	// Sync Worker component if enabled (supports in-place update via AdvancedStatefulSet)
	if runtimeClass.Topology.Worker != nil && !runtime.Spec.Worker.Disabled {
		workerIdentity := &common.ComponentIdentity{
			Name:      common.GetCacheComponentName(e.name, common.ComponentTypeWorker),
			Namespace: e.namespace,
		}
		manager := component.NewComponentHelper(common.ComponentTypeWorker, e.Client)
		// Mirror the creation path: the tiered store memory quota is charged on top
		// of the resolved baseline, whether that came from the CacheRuntime or from
		// the CacheRuntimeClass template. See TransformRuntimeTieredStore.
		//
		// The quota is read back from the workload rather than recomputed from the
		// spec: tieredStore is not a supported update field, and SyncComponentSpec
		// only patches resources, so a spec-derived quota would move the container's
		// memory while the tmpfs volumes kept their original size.
		podSpec, err := manager.GetPodSpec(ctx.Context, workerIdentity)
		if err != nil {
			e.Log.Error(err, "failed to read the worker pod spec", "component", workerIdentity.Name)
			return conflictMessages, nil, err
		}
		workerResources, conflictMessage := e.validDesiredResources(runtime, common.ComponentTypeWorker,
			desiredComponentResources(runtime.Spec.Worker.Resources, runtimeClass.Topology.Worker), podSpec)
		if conflictMessage != "" {
			conflictMessages = append(conflictMessages, conflictMessage)
		}
		// nil only when the merged resources conflict: leave them unsynced.
		if workerResources != nil {
			resources := withTieredStoreMemoryQuota(*workerResources, chargedTieredStoreMemoryQuota(podSpec))
			workerResources = &resources
		}
		workerTemplateImage := componentTemplateImage(runtimeClass.Topology.Worker)
		e.reportIncompleteVersion(runtime, common.ComponentTypeWorker, runtime.Spec.Worker.RuntimeVersion, workerTemplateImage)

		tieredStoreCond = e.checkWorkerTieredStoreDrift(runtime, podSpec)

		workerSpec := component.ComponentSpec{
			Version:   desiredComponentVersion(runtime.Spec.Worker.RuntimeVersion, workerTemplateImage),
			Resources: workerResources,
			Replicas:  &runtime.Spec.Worker.Replicas,
		}
		if err := manager.SyncComponentSpec(ctx.Context, workerIdentity, workerSpec); err != nil {
			e.Log.Error(err, "failed to sync worker component spec", "component", workerIdentity.Name)
			return conflictMessages, tieredStoreCond, err
		}
	} else if _, existing := utils.GetRuntimeCondition(runtime.Status.Conditions, datav1alpha1.RuntimeTieredStoreSynced); existing != nil {
		cond := utils.NewRuntimeCondition(datav1alpha1.RuntimeTieredStoreSynced, "WorkerDisabled",
			"Worker component is disabled or absent from topology; tieredStore sync is not applicable.", corev1.ConditionUnknown)
		tieredStoreCond = &cond
	}

	// Note: Client component is NOT synced here because it uses DaemonSet which does not support in-place update
	// Client component will be recreated when spec changes

	return conflictMessages, tieredStoreCond, nil
}

// updateRuntimeConditions persists non-nil status conditions when checkAndUpdateRuntimeStatus
// cannot run or fails, skipping the status write if nothing changed.
func (e *CacheEngine) updateRuntimeConditions(ctx cruntime.ReconcileRequestContext, conditions ...*datav1alpha1.RuntimeCondition) error {
	var latestRuntime *datav1alpha1.CacheRuntime
	var pendingEvents []datav1alpha1.RuntimeCondition

	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		latestRuntime = nil
		pendingEvents = nil
		latest, err := e.getRuntime()
		if err != nil {
			return err
		}
		before := latest.Status.DeepCopy()
		pendingEvents = applyRuntimeConditions(&latest.Status, conditions...)
		if reflect.DeepEqual(*before, latest.Status) {
			return nil
		}
		if err := e.Client.Status().Update(ctx.Context, latest); err != nil {
			return err
		}
		latestRuntime = latest
		return nil
	})
	if err == nil {
		e.recordConditionEvents(latestRuntime, pendingEvents)
	}
	return err
}

// checkWorkerTieredStoreDrift renders expected volumes via TransformRuntimeTieredStore and compares
// them against generated tiered store volumes on the worker pod spec. Because tieredStore volumes
// cannot be updated in-place after creation, invalid specs and pod-level drift are surfaced via
// the TieredStoreSynced condition (and transition Warning events).
//
// TODO(#6192, #6299): syncRuntimeValueConfigMap still recomputes worker.tieredStoreLevels from the
// edited spec before this check runs; follow up in #6299 to keep ConfigMap levels aligned with the workload.
func (e *CacheEngine) checkWorkerTieredStoreDrift(runtime *datav1alpha1.CacheRuntime, podSpec *corev1.PodSpec) *datav1alpha1.RuntimeCondition {
	if podSpec == nil {
		return nil
	}

	expectedPod := &corev1.PodSpec{Containers: []corev1.Container{{}}}
	if err := e.TransformRuntimeTieredStore(&runtime.Spec.Worker.TieredStore, expectedPod); err != nil {
		msg := fmt.Sprintf("Worker tieredStore is invalid: %v. Fix spec.worker.tieredStore.", err)
		e.Log.V(1).Info("worker tieredStore spec is invalid", "reason", err.Error())
		cond := utils.NewRuntimeCondition(datav1alpha1.RuntimeTieredStoreSynced, common.RuntimeTieredStoreInvalid, msg, corev1.ConditionFalse)
		return &cond
	}

	want := tieredStoreVolumesMap(expectedPod.Volumes, false)
	got := tieredStoreVolumesMap(podSpec.Volumes, true)
	if len(want) == 0 && len(got) == 0 {
		if _, existing := utils.GetRuntimeCondition(runtime.Status.Conditions, datav1alpha1.RuntimeTieredStoreSynced); existing == nil {
			return nil
		}
	}

	var driftMsgs []string
	for _, name := range utils.OrderedKeys(want) {
		gotVol, exists := got[name]
		if !exists {
			driftMsgs = append(driftMsgs, fmt.Sprintf("volume %s expected by spec tieredStore not found in worker pod", name))
		} else if !tieredStoreVolumeEqual(want[name], gotVol) {
			driftMsgs = append(driftMsgs, describeTieredStoreVolumeDiff(name, want[name], gotVol))
		}
	}
	for _, name := range utils.OrderedKeys(got) {
		if _, expected := want[name]; !expected {
			driftMsgs = append(driftMsgs, fmt.Sprintf("worker pod volume %s is not declared in spec tieredStore", name))
		}
	}

	if len(driftMsgs) == 0 {
		cond := utils.NewRuntimeCondition(datav1alpha1.RuntimeTieredStoreSynced, datav1alpha1.RuntimeTieredStoreSyncedReason, "Worker tieredStore matches pod volumes.", corev1.ConditionTrue)
		return &cond
	}

	msg := fmt.Sprintf("Worker tieredStore cannot be updated in-place after creation: %s. Delete and recreate the CacheRuntime to apply changes.", strings.Join(driftMsgs, "; "))
	e.Log.V(1).Info("worker tieredStore drift detected", "reasons", driftMsgs)
	cond := utils.NewRuntimeCondition(datav1alpha1.RuntimeTieredStoreSynced, common.RuntimeTieredStoreConflict, msg, corev1.ConditionFalse)
	return &cond
}

func describeTieredStoreVolumeDiff(name string, want, got corev1.Volume) string {
	wantNorm := normalizeTieredStoreVolume(want)
	gotNorm := normalizeTieredStoreVolume(got)

	var details []string
	switch {
	case wantNorm.EmptyDir != nil && gotNorm.EmptyDir != nil:
		details = describeEmptyDirDiff(wantNorm.EmptyDir, gotNorm.EmptyDir)
	case wantNorm.HostPath != nil && gotNorm.HostPath != nil:
		details = describeHostPathDiff(wantNorm.HostPath, gotNorm.HostPath)
	default:
		details = []string{fmt.Sprintf("volumeSource spec=%s pod=%s", volumeSourceKind(wantNorm), volumeSourceKind(gotNorm))}
	}

	if len(details) == 0 {
		return fmt.Sprintf("worker pod volume %s differs from spec tieredStore", name)
	}
	return fmt.Sprintf("worker pod volume %s differs from spec tieredStore (%s)", name, strings.Join(details, ", "))
}

func describeEmptyDirDiff(want, got *corev1.EmptyDirVolumeSource) []string {
	var details []string
	if want.Medium != got.Medium {
		details = append(details, fmt.Sprintf("medium spec=%q pod=%q", want.Medium, got.Medium))
	}
	if !quantitiesEqual(want.SizeLimit, got.SizeLimit) {
		details = append(details, fmt.Sprintf("sizeLimit spec=%s pod=%s", formatQuantity(want.SizeLimit), formatQuantity(got.SizeLimit)))
	}
	return details
}

func describeHostPathDiff(want, got *corev1.HostPathVolumeSource) []string {
	var details []string
	if want.Path != got.Path {
		details = append(details, fmt.Sprintf("path spec=%q pod=%q", want.Path, got.Path))
	}
	if !hostPathTypesEqual(want.Type, got.Type) {
		details = append(details, fmt.Sprintf("type spec=%q pod=%q", formatHostPathType(want.Type), formatHostPathType(got.Type)))
	}
	return details
}

func quantitiesEqual(a, b *resource.Quantity) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Cmp(*b) == 0
}

func formatQuantity(q *resource.Quantity) string {
	if q == nil {
		return "<unset>"
	}
	return q.String()
}

func hostPathTypesEqual(a, b *corev1.HostPathType) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func formatHostPathType(t *corev1.HostPathType) string {
	if t == nil {
		return ""
	}
	return string(*t)
}

func volumeSourceKind(vol corev1.Volume) string {
	switch {
	case vol.EmptyDir != nil:
		return "emptyDir"
	case vol.HostPath != nil:
		return "hostPath"
	default:
		return "other"
	}
}

func tieredStoreVolumesMap(volumes []corev1.Volume, filterGenerated bool) map[string]corev1.Volume {
	result := make(map[string]corev1.Volume)
	for _, vol := range volumes {
		if filterGenerated && !isGeneratedTieredStoreVolumeName(vol.Name) {
			continue
		}
		result[vol.Name] = vol
	}
	return result
}

func tieredStoreVolumeEqual(want, got corev1.Volume) bool {
	return equality.Semantic.DeepEqual(normalizeTieredStoreVolume(want), normalizeTieredStoreVolume(got))
}

// normalizeTieredStoreVolume treats nil HostPath.Type and *HostPathUnset equivalently
// because the Kubernetes API server may default nil HostPath.Type to HostPathUnset.
func normalizeTieredStoreVolume(vol corev1.Volume) corev1.Volume {
	out := *vol.DeepCopy()
	if out.HostPath != nil && out.HostPath.Type != nil && *out.HostPath.Type == corev1.HostPathUnset {
		out.HostPath.Type = nil
	}
	return out
}

// desiredComponentResources resolves the resources that should be synced to a
// component's workload. It mirrors the creation path: the values set on the CacheRuntime
// are overlaid key by key on the CacheRuntimeClass template baseline, so a key the
// CacheRuntime does not name keeps the template value. When neither side declares a key,
// it is cleared from the workload.
//
// Only the first container is considered, matching the creation path, which also only
// fills in resources for Containers[0].
func desiredComponentResources(runtimeResources corev1.ResourceRequirements, componentDefinition *datav1alpha1.RuntimeComponentDefinition) *corev1.ResourceRequirements {
	var templateResources corev1.ResourceRequirements
	if componentDefinition != nil && len(componentDefinition.Template.Spec.Containers) > 0 {
		templateResources = componentDefinition.Template.Spec.Containers[0].Resources
	}

	desired := mergeResourceRequirements(templateResources, runtimeResources)
	return &desired
}

func (e *CacheEngine) syncDatasetCacheStates(ctx cruntime.ReconcileRequestContext, runtime *datav1alpha1.CacheRuntime, runtimeClass *datav1alpha1.CacheRuntimeClass) (err error) {
	cacheStates, err := e.GetCacheStates(runtime, runtimeClass)
	if err != nil {
		e.Log.Error(err, "Failed to get cache states, keeping previous cache states in dataset status")
		// not blocking the sync flow when failed to get cache states
		return nil
	}

	err = retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		dataset, err := utils.GetDataset(e.Client, e.name, e.namespace)
		if err != nil {
			return err
		}
		datasetToUpdate := dataset.DeepCopy()

		datasetToUpdate.Status.CacheStates = cacheStates
		datasetToUpdate.Status.FileNum = cacheStates[common.FileNum]
		datasetToUpdate.Status.UfsTotal = cacheStates[common.UfsTotal]

		if !reflect.DeepEqual(dataset.Status, datasetToUpdate.Status) {
			e.Log.Info("the dataset status", "status", datasetToUpdate.Status)
			err = e.Client.Status().Update(ctx.Context, datasetToUpdate)
			if err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return utils.LoggingErrorExceptConflict(e.Log, err, "Failed to Update dataset",
			types.NamespacedName{Namespace: e.namespace, Name: e.name})
	}

	return
}

// validDesiredResources returns the desired resources to sync to the workload whose pod spec
// is given, along with the exact warning message if a conflict is found.
// When the merged requests and limits conflict it emits a Warning event on the
// runtime naming the conflicting keys and returns nil, so the sync leaves the workload's
// resources as they are while image and replicas still sync. Container claims the sync would
// add without the workload's pod spec declaring them are dropped with a Warning event, and the
// rest is still synced:
// without DynamicResourceAllocation the API server ignores claims anyway, so they must not
// hold back a requests or limits edit.
func (e *CacheEngine) validDesiredResources(runtime *datav1alpha1.CacheRuntime, componentType common.ComponentType,
	desired *corev1.ResourceRequirements, podSpec *corev1.PodSpec) (*corev1.ResourceRequirements, string) {
	if desired == nil {
		return nil, ""
	}
	if err := validateResourceRequirements(*desired); err != nil {
		e.Log.Info("Skip syncing conflicting resources", "component", componentType, "conflicts", err.Error())
		message := fmt.Sprintf("%s resources are not synced: the CacheRuntime and its CacheRuntimeClass template merge into %v",
			componentType, err)
		if e.Recorder != nil {
			e.Recorder.Event(runtime, corev1.EventTypeWarning, common.RuntimeResourcesConflict, message)
		}
		return nil, message
	}

	declared, undeclared := splitDeclaredClaims(desired.Claims, podSpec)
	if len(undeclared) == 0 {
		return desired, ""
	}
	e.Log.Info("Skip syncing claims the workload does not declare", "component", componentType, "claims", undeclared)
	message := fmt.Sprintf("%s resource claims %s are not synced: the workload's pod-level resourceClaims do not declare them; recreate the CacheRuntime to add them",
		componentType, strings.Join(undeclared, ", "))
	if e.Recorder != nil {
		e.Recorder.Event(runtime, corev1.EventTypeWarning, common.RuntimeResourcesConflict, message)
	}
	synced := desired.DeepCopy()
	synced.Claims = declared
	return synced, message
}
