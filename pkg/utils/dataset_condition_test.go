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

package utils

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
)

var _ = Describe("NewDatasetCondition", func() {
	It("fills type, status, reason and message and sets both times", func() {
		before := time.Now().Truncate(time.Second)

		cond := NewDatasetCondition(datav1alpha1.DatasetReady, "SomeReason", "some message", v1.ConditionTrue)

		after := time.Now()

		Expect(cond.Type).To(Equal(datav1alpha1.DatasetReady))
		Expect(cond.Status).To(Equal(v1.ConditionTrue))
		Expect(cond.Reason).To(Equal("SomeReason"))
		Expect(cond.Message).To(Equal("some message"))
		Expect(cond.LastTransitionTime.Time).NotTo(BeTemporally("<", before))
		Expect(cond.LastTransitionTime.Time).NotTo(BeTemporally(">", after))
		Expect(cond.LastUpdateTime.Time).NotTo(BeTemporally("<", before))
		Expect(cond.LastUpdateTime.Time).NotTo(BeTemporally(">", after))
	})
})

var _ = Describe("UpdateDatasetCondition", func() {
	oldTransitionTime := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	oldUpdateTime := metav1.NewTime(oldTransitionTime.Add(time.Minute))
	newTransitionTime := metav1.NewTime(oldTransitionTime.Add(time.Hour))
	newUpdateTime := metav1.NewTime(newTransitionTime.Add(time.Minute))

	existing := func(condType datav1alpha1.DatasetConditionType, status v1.ConditionStatus) datav1alpha1.DatasetCondition {
		return datav1alpha1.DatasetCondition{
			Type:               condType,
			Status:             status,
			Reason:             "OldReason",
			Message:            "old message",
			LastTransitionTime: oldTransitionTime,
			LastUpdateTime:     oldUpdateTime,
		}
	}

	replacement := func(condType datav1alpha1.DatasetConditionType, status v1.ConditionStatus) datav1alpha1.DatasetCondition {
		cond := existing(condType, status)
		cond.Reason = "NewReason"
		cond.Message = "new message"
		cond.LastTransitionTime = newTransitionTime
		cond.LastUpdateTime = newUpdateTime
		return cond
	}

	It("appends a condition to nil conditions", func() {
		cond := replacement(datav1alpha1.DatasetReady, v1.ConditionTrue)

		result := UpdateDatasetCondition(nil, cond)

		Expect(result).To(Equal([]datav1alpha1.DatasetCondition{cond}))
	})

	It("appends a condition whose type is not present", func() {
		old := existing(datav1alpha1.DatasetInitialized, v1.ConditionTrue)
		cond := replacement(datav1alpha1.DatasetReady, v1.ConditionTrue)

		result := UpdateDatasetCondition([]datav1alpha1.DatasetCondition{old}, cond)

		Expect(result).To(Equal([]datav1alpha1.DatasetCondition{old, cond}))
	})

	It("keeps the old transition time but takes the rest when the status is unchanged", func() {
		before := existing(datav1alpha1.DatasetInitialized, v1.ConditionTrue)
		after := existing(datav1alpha1.DatasetUpdating, v1.ConditionFalse)
		cond := replacement(datav1alpha1.DatasetReady, v1.ConditionTrue)

		result := UpdateDatasetCondition([]datav1alpha1.DatasetCondition{before, existing(datav1alpha1.DatasetReady, v1.ConditionTrue), after}, cond)

		expected := cond
		expected.LastTransitionTime = oldTransitionTime
		Expect(result).To(Equal([]datav1alpha1.DatasetCondition{before, expected, after}))
	})

	It("takes the new transition time when the status changed", func() {
		cond := replacement(datav1alpha1.DatasetReady, v1.ConditionFalse)

		result := UpdateDatasetCondition([]datav1alpha1.DatasetCondition{existing(datav1alpha1.DatasetReady, v1.ConditionTrue)}, cond)

		Expect(result).To(Equal([]datav1alpha1.DatasetCondition{cond}))
	})
})

var _ = Describe("GetDatasetCondition", func() {
	It("returns -1 and nil for nil or empty conditions or a missing type", func() {
		index, cond := GetDatasetCondition(nil, datav1alpha1.DatasetReady)
		Expect(index).To(Equal(-1))
		Expect(cond).To(BeNil())

		index, cond = GetDatasetCondition([]datav1alpha1.DatasetCondition{}, datav1alpha1.DatasetReady)
		Expect(index).To(Equal(-1))
		Expect(cond).To(BeNil())

		conditions := []datav1alpha1.DatasetCondition{{Type: datav1alpha1.DatasetInitialized}}
		index, cond = GetDatasetCondition(conditions, datav1alpha1.DatasetReady)
		Expect(index).To(Equal(-1))
		Expect(cond).To(BeNil())
	})

	It("returns the index and a pointer into the slice for a present type", func() {
		conditions := []datav1alpha1.DatasetCondition{{Type: datav1alpha1.DatasetInitialized}, {Type: datav1alpha1.DatasetReady}}

		index, cond := GetDatasetCondition(conditions, datav1alpha1.DatasetReady)

		Expect(index).To(Equal(1))
		Expect(cond).To(BeIdenticalTo(&conditions[1]))
	})

	It("returns the first match when a type appears more than once", func() {
		conditions := []datav1alpha1.DatasetCondition{
			{Type: datav1alpha1.DatasetInitialized},
			{Type: datav1alpha1.DatasetReady, Reason: "First"},
			{Type: datav1alpha1.DatasetReady, Reason: "Second"},
		}

		index, cond := GetDatasetCondition(conditions, datav1alpha1.DatasetReady)

		Expect(index).To(Equal(1))
		Expect(cond).To(BeIdenticalTo(&conditions[1]))
	})
})

var _ = Describe("IsDatasetConditionExist", func() {
	conditions := []datav1alpha1.DatasetCondition{
		{Type: datav1alpha1.DatasetInitialized, Status: v1.ConditionTrue},
		{Type: datav1alpha1.DatasetReady, Status: v1.ConditionFalse},
		{Type: datav1alpha1.DatasetUpdating, Status: v1.ConditionUnknown},
	}

	DescribeTable("reports whether a condition of the same type exists with status True",
		func(conditions []datav1alpha1.DatasetCondition, condType datav1alpha1.DatasetConditionType, expected bool) {
			// Only the type of the queried condition is used; its status is ignored.
			Expect(IsDatasetConditionExist(conditions, datav1alpha1.DatasetCondition{Type: condType, Status: v1.ConditionFalse})).To(Equal(expected))
		},
		Entry("present with status True", conditions, datav1alpha1.DatasetInitialized, true),
		Entry("present with status False", conditions, datav1alpha1.DatasetReady, false),
		Entry("present with status Unknown", conditions, datav1alpha1.DatasetUpdating, false),
		Entry("type not present", conditions, datav1alpha1.RuntimeScheduled, false),
		Entry("nil conditions", nil, datav1alpha1.DatasetReady, false),
	)
})
