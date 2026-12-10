/*
Copyright 2023 The Fluid Authors.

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

package kubeclient

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/utils"
	corev1 "k8s.io/api/core/v1"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	persistentVolumeClaimProtectionFinalizerName = "kubernetes.io/pvc-protection"
)

var (
	pvcDeleteTimeout = 30 * time.Second
)

func GetPersistentVolume(client client.Reader, name string) (pv *corev1.PersistentVolume, err error) {
	return GetPersistentVolumeWithContext(context.TODO(), client, name)
}

func GetPersistentVolumeWithContext(ctx context.Context, client client.Reader, name string) (pv *corev1.PersistentVolume, err error) {
	pv = &corev1.PersistentVolume{}
	err = client.Get(ctx, types.NamespacedName{Name: name}, pv)
	if err != nil {
		return nil, err
	}

	return pv, nil
}

// IsPersistentVolumeExist checks if the persistent volume exists given name and annotations of the PV.
func IsPersistentVolumeExist(client client.Client, name string, annotations map[string]string) (found bool, err error) {
	return IsPersistentVolumeExistWithContext(context.TODO(), client, name, annotations)
}

func IsPersistentVolumeExistWithContext(ctx context.Context, client client.Client, name string, annotations map[string]string) (found bool, err error) {
	key := types.NamespacedName{
		Name: name,
	}

	pv := &corev1.PersistentVolume{}

	err = client.Get(ctx, key, pv)
	if err != nil {
		if apierrs.IsNotFound(err) {
			found = false
			err = nil
		}
	} else if len(pv.Annotations) == 0 {
		found = false
	} else {
		for k, v := range annotations {
			value := pv.Annotations[k]
			if value != v {
				found = false
				log.Info("The expected pv's annotation doesn't equal to what it has", "key", k,
					"expectedValue", v,
					"actualValue", value)
				return
			}
		}
		log.Info("The persistentVolume exist", "name", name,
			"annotaitons", annotations)
		found = true
	}

	return found, err
}

// IsPersistentVolumeClaimExist checks if the persistent volume claim exists given name, namespace and annotations of the PVC.
func IsPersistentVolumeClaimExist(client client.Client, name, namespace string, annotations map[string]string) (found bool, err error) {
	return IsPersistentVolumeClaimExistWithContext(context.TODO(), client, name, namespace, annotations)
}

func IsPersistentVolumeClaimExistWithContext(ctx context.Context, client client.Client, name, namespace string, annotations map[string]string) (found bool, err error) {
	key := types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}

	pvc := &corev1.PersistentVolumeClaim{}
	err = client.Get(ctx, key, pvc)
	if err != nil {
		if apierrs.IsNotFound(err) {
			found = false
			err = nil
		}
	} else if len(pvc.Annotations) == 0 {
		found = false
	} else {
		for k, v := range annotations {
			value := pvc.Annotations[k]
			if value != v {
				found = false
				log.Info("The expected pvc's annotation doesn't equal to what it has", "key", k,
					"expectedValue", v,
					"actualValue", value)
				return
			}
		}
		log.Info("The persistentVolumeClaim exist", "name", name,
			"annotaitons", annotations)
		found = true
	}

	return found, err

}

// DeletePersistentVolume deletes volume
func DeletePersistentVolume(client client.Client, name string) (err error) {
	return DeletePersistentVolumeWithContext(context.TODO(), client, name)
}

func DeletePersistentVolumeWithContext(ctx context.Context, client client.Client, name string) (err error) {
	key := types.NamespacedName{
		Name: name,
	}
	found := false
	pv := &corev1.PersistentVolume{}
	if err = client.Get(ctx, key, pv); err != nil {
		if apierrs.IsNotFound(err) {
			log.V(1).Info("Skip deleting the PersistentVolume because it was not found", "name", name)
			found = false
			err = nil
		} else {
			return
		}
	} else {
		found = true
	}
	if found {
		err = client.Delete(ctx, pv)
		if err != nil && !apierrs.IsNotFound(err) {
			return fmt.Errorf("error deleting pv %s: %s", name, err.Error())
		}
	}

	return
}

// DeletePersistentVolumeClaim deletes volume claim
func DeletePersistentVolumeClaim(client client.Client, name, namespace string) (err error) {
	return DeletePersistentVolumeClaimWithContext(context.TODO(), client, name, namespace)
}

func DeletePersistentVolumeClaimWithContext(ctx context.Context, client client.Client, name, namespace string) (err error) {
	key := types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}

	found := false
	pvc := &corev1.PersistentVolumeClaim{}
	if err = client.Get(ctx, key, pvc); err != nil {
		if apierrs.IsNotFound(err) {
			log.V(1).Info("Skip deleting the PersistentVolumeClaim because it was not found", "name", name,
				"namespace", namespace)
			found = false
			err = nil
		} else {
			return
		}
	} else {
		found = true
	}
	if found {
		if !pvc.DeletionTimestamp.IsZero() {
			log.V(1).Info("pvc already has deletionTimeStamp, skip deletion", "name", pvc.Name, "namespace", pvc.Namespace)
			return nil
		}
		log.V(1).Info("deleting pvc", "name", pvc.Name, "namespace", pvc.Namespace)
		err = client.Delete(ctx, pvc)
		if err != nil && !apierrs.IsNotFound(err) {
			return fmt.Errorf("error deleting pvc %s: %s", name, err.Error())
		}
	}

	return
}

// GetPVCsFromPod get PersistVolumeClaims of pod
func GetPVCsFromPod(pod corev1.Pod) (pvcs []corev1.Volume) {
	for _, volume := range pod.Spec.Volumes {
		if volume.VolumeSource.PersistentVolumeClaim != nil {
			pvcs = append(pvcs, volume)
		}
	}
	return pvcs
}

// GetPvcMountPods get pods that mounted the specific pvc for a given namespace
func GetPvcMountPods(e client.Client, pvcName, namespace string) ([]corev1.Pod, error) {
	return GetPvcMountPodsWithContext(context.TODO(), e, pvcName, namespace)
}

func GetPvcMountPodsWithContext(ctx context.Context, e client.Client, pvcName, namespace string) ([]corev1.Pod, error) {
	nsPods := corev1.PodList{}
	err := e.List(ctx, &nsPods, &client.ListOptions{
		Namespace: namespace,
	})
	if err != nil {
		log.Error(err, "Failed to list pods")
		return []corev1.Pod{}, err
	}
	var pods []corev1.Pod
	for _, pod := range nsPods.Items {
		pvcs := GetPVCsFromPod(pod)
		for _, pvc := range pvcs {
			if pvc.PersistentVolumeClaim.ClaimName == pvcName {
				pods = append(pods, pod)
			}
		}
	}
	return pods, err
}

// GetDatasetInUsePods gets the pods in the namespace whose fluid.io/datasets-in-use annotation contains the dataset.
func GetDatasetInUsePods(e client.Client, datasetName, namespace string) ([]corev1.Pod, error) {
	return GetDatasetInUsePodsWithContext(context.TODO(), e, datasetName, namespace)
}

func GetDatasetInUsePodsWithContext(ctx context.Context, e client.Client, datasetName, namespace string) ([]corev1.Pod, error) {
	nsPods := corev1.PodList{}
	err := e.List(ctx, &nsPods, &client.ListOptions{
		Namespace: namespace,
	})
	if err != nil {
		log.Error(err, "Failed to list pods")
		return []corev1.Pod{}, err
	}
	var pods []corev1.Pod
	for _, pod := range nsPods.Items {
		if utils.ContainsString(GetDatasetsInUseFromPod(&pod), datasetName) {
			pods = append(pods, pod)
		}
	}
	return pods, nil
}

// GetPvcMountNodes get nodes which have pods mounted the specific pvc for a given namespace
// it will only return a map of nodeName and amount of PvcMountPods on it
// if the Pvc mount Pod has completed, it will be ignored
// if fail to get pvc mount Nodes, treat every nodes as with no PVC mount Pods
func GetPvcMountNodes(e client.Client, pvcName, namespace string) (map[string]int64, error) {
	pvcMountNodes := map[string]int64{}
	pvcMountPods, err := GetPvcMountPods(e, pvcName, namespace)
	if err != nil {
		log.Error(err, "Failed to get PVC Mount Nodes because cannot list pods")
		return pvcMountNodes, err
	}

	for _, pod := range pvcMountPods {
		if IsCompletePod(&pod) {
			continue
		}
		nodeName := pod.Spec.NodeName
		if nodeName == "" {
			continue
		}
		if _, found := pvcMountNodes[nodeName]; !found {
			pvcMountNodes[nodeName] = 1
		} else {
			pvcMountNodes[nodeName] = pvcMountNodes[nodeName] + 1
		}
	}
	return pvcMountNodes, nil
}

// RemoveProtectionFinalizer removes finalizers of PersistentVolumeClaim
// if all owners that this PVC is mounted by are inactive (Succeed or Failed)
func RemoveProtectionFinalizer(client client.Client, name, namespace string) (err error) {
	return RemoveProtectionFinalizerWithContext(context.TODO(), client, name, namespace)
}

func RemoveProtectionFinalizerWithContext(ctx context.Context, client client.Client, name, namespace string) (err error) {
	key := types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}

	pvc := &corev1.PersistentVolumeClaim{}
	err = client.Get(ctx, key, pvc)
	if err != nil {
		return err
	}

	// try to remove finalizer "pvc-protection"
	log.Info("Remove finalizer pvc-protection")
	finalizers := utils.RemoveString(pvc.Finalizers, persistentVolumeClaimProtectionFinalizerName)
	pvc.SetFinalizers(finalizers)
	if err = client.Update(ctx, pvc); err != nil {
		log.Error(err, "Failed to remove finalizer",
			"Finalizer", persistentVolumeClaimProtectionFinalizerName)
		return err
	}

	return err
}

// ShouldDeleteDataset return no err when no pod is using the dataset
// A pod uses the dataset if its fluid.io/datasets-in-use annotation contains the dataset or it mounts the dataset's PVC.
// If cannot list pods, cannot get PVC, or running pod is using the dataset, return corresponding error
func ShouldDeleteDataset(client client.Client, name, namespace string) (err error) {
	// 1. check if a running pod's fluid.io/datasets-in-use annotation contains the dataset.
	inUsePods, err := GetDatasetInUsePods(client, name, namespace)
	if err != nil {
		return
	}
	for _, pod := range inUsePods {
		if !IsCompletePod(&pod) {
			err = fmt.Errorf("can not delete dataset "+
				"because Pod %v in Namespace %v is using it", pod.Name, pod.Namespace)
			return
		}
	}

	// 2. Check if the pvc exists
	exist, err := IsPersistentVolumeClaimExist(client, name, namespace, common.GetExpectedFluidAnnotations())
	if err != nil {
		return
	}
	if !exist {
		return nil
	}

	// 3. check if the pod on it is running
	pods, err := GetPvcMountPods(client, name, namespace)
	if err != nil {
		return
	}
	for _, pod := range pods {
		if !IsCompletePod(&pod) {
			err = fmt.Errorf("can not delete dataset "+
				"because Pod %v in Namespace %v is using it", pod.Name, pod.Namespace)
			return
		}
	}
	return nil
}

// ShouldRemoveProtectionFinalizer check if should remove pvc-protection finalizer by force.
// Force-removal happens only when it matches both the two following conditions:
//  1. PVC's in Terminating state for over than 30 seconds
//  2. PVC's not actively used by any pods
func ShouldRemoveProtectionFinalizer(client client.Client, name, namespace string) (should bool, err error) {
	return ShouldRemoveProtectionFinalizerWithContext(context.TODO(), client, name, namespace)
}

func ShouldRemoveProtectionFinalizerWithContext(ctx context.Context, client client.Client, name, namespace string) (should bool, err error) {
	key := types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}
	pvc := &corev1.PersistentVolumeClaim{}
	err = client.Get(ctx, key, pvc)
	if err != nil {
		return
	}

	if pvc.DeletionTimestamp.IsZero() ||
		!utils.ContainsString(pvc.Finalizers, persistentVolumeClaimProtectionFinalizerName) {
		return
	}

	// only force remove finalizer after 30 seconds' Terminating state
	then := pvc.DeletionTimestamp.Add(pvcDeleteTimeout)
	now := time.Now()
	if now.Before(then) {
		log.V(1).Info("can not remove pvc-protection finalizer before reached expected timeout",
			"Remaining seconds:", then.Sub(now).Seconds())
		return
	}

	// get pods which mounted this pvc
	pods, err := GetPvcMountPodsWithContext(ctx, client, name, namespace)
	if err != nil {
		return
	}
	// check pods status
	for _, pod := range pods {
		if !IsCompletePod(&pod) {
			err = fmt.Errorf("can not remove pvc-protection finalizer "+
				"because Pod %v in Namespace %v is not completed", pod.Name, pod.Namespace)
			return
		}
	}

	should = true

	return
}

// CheckIfPVCIsDataset checks if the pvc is dataset
func CheckIfPVCIsDataset(pvc *corev1.PersistentVolumeClaim) (isDataset bool) {
	if pvc == nil || pvc.Labels == nil {
		return
	}

	for labelKey := range pvc.Labels {
		if strings.HasPrefix(labelKey, common.LabelAnnotationStorageCapacityPrefix) {
			isDataset = true
			break
		}
	}

	if _, exists := common.GetManagerDatasetFromLabels(pvc.Labels); exists {
		isDataset = true
	}

	return
}

// GetReferringDatasetPVCInfo check whether the PVC is a referring dataset PVC
func GetReferringDatasetPVCInfo(pvc *corev1.PersistentVolumeClaim) (ok bool, name string, namespace string) {
	name = pvc.Labels[common.LabelAnnotationDatasetReferringName]
	namespace, ok = pvc.Labels[common.LabelAnnotationDatasetReferringNameSpace]

	return
}

// SetPVCDeleteTimeout is only for test case usage
func SetPVCDeleteTimeout(timeout time.Duration) {
	pvcDeleteTimeout = timeout
}
