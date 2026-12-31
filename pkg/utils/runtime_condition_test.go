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

	data "github.com/fluid-cloudnative/fluid/api/v1alpha1"
)

var _ = Describe("UpdateRuntimeCondition", func() {
	oldTransitionTime := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	oldProbeTime := metav1.NewTime(oldTransitionTime.Add(time.Minute))
	newTransitionTime := metav1.NewTime(oldTransitionTime.Add(time.Hour))
	newProbeTime := metav1.NewTime(newTransitionTime.Add(time.Minute))

	existing := func(condType data.RuntimeConditionType, status v1.ConditionStatus) data.RuntimeCondition {
		return data.RuntimeCondition{
			Type:               condType,
			Status:             status,
			Reason:             "OldReason",
			Message:            "old message",
			LastTransitionTime: oldTransitionTime,
			LastProbeTime:      oldProbeTime,
		}
	}

	replacement := func(condType data.RuntimeConditionType, status v1.ConditionStatus) data.RuntimeCondition {
		cond := existing(condType, status)
		cond.Reason = "NewReason"
		cond.Message = "new message"
		cond.LastTransitionTime = newTransitionTime
		cond.LastProbeTime = newProbeTime
		return cond
	}

	It("appends a condition whose type is not present", func() {
		old := existing(data.RuntimeMasterReady, v1.ConditionTrue)
		conditions := []data.RuntimeCondition{old}
		cond := replacement(data.RuntimeWorkersReady, v1.ConditionTrue)

		result := UpdateRuntimeCondition(conditions, cond)

		Expect(result).To(Equal([]data.RuntimeCondition{old, cond}))
	})

	It("does not modify the input slice", func() {
		conditions := []data.RuntimeCondition{existing(data.RuntimeWorkerScaledOut, v1.ConditionTrue)}
		cond := replacement(data.RuntimeWorkerScaledOut, v1.ConditionTrue)

		result := UpdateRuntimeCondition(conditions, cond)

		Expect(result).To(Equal([]data.RuntimeCondition{cond}))
		Expect(conditions[0]).To(Equal(existing(data.RuntimeWorkerScaledOut, v1.ConditionTrue)))
	})

	DescribeTable("keeps an existing once-only initialized condition unchanged", func(condType data.RuntimeConditionType) {
		old := existing(condType, v1.ConditionTrue)
		cond := replacement(condType, v1.ConditionFalse)

		result := UpdateRuntimeCondition([]data.RuntimeCondition{old}, cond)

		Expect(result).To(Equal([]data.RuntimeCondition{old}))
	},
		Entry("master", data.RuntimeMasterInitialized),
		Entry("workers", data.RuntimeWorkersInitialized),
		Entry("fuses", data.RuntimeFusesInitialized),
	)

	DescribeTable("keeps the old times of a ready condition whose status is unchanged", func(condType data.RuntimeConditionType) {
		cond := replacement(condType, v1.ConditionTrue)

		result := UpdateRuntimeCondition([]data.RuntimeCondition{existing(condType, v1.ConditionTrue)}, cond)

		expected := cond
		expected.LastTransitionTime = oldTransitionTime
		expected.LastProbeTime = oldProbeTime
		Expect(result).To(Equal([]data.RuntimeCondition{expected}))
	},
		Entry("master", data.RuntimeMasterReady),
		Entry("workers", data.RuntimeWorkersReady),
		Entry("fuses", data.RuntimeFusesReady),
	)

	DescribeTable("takes the new times of a ready condition whose status changed", func(condType data.RuntimeConditionType) {
		cond := replacement(condType, v1.ConditionFalse)

		result := UpdateRuntimeCondition([]data.RuntimeCondition{existing(condType, v1.ConditionTrue)}, cond)

		Expect(result).To(Equal([]data.RuntimeCondition{cond}))
	},
		Entry("master", data.RuntimeMasterReady),
		Entry("workers", data.RuntimeWorkersReady),
		Entry("fuses", data.RuntimeFusesReady),
	)

	It("replaces other condition types including their times", func() {
		before := existing(data.RuntimeMasterReady, v1.ConditionTrue)
		after := existing(data.RuntimeFusesReady, v1.ConditionFalse)
		cond := replacement(data.RuntimeWorkerScaledIn, v1.ConditionTrue)

		result := UpdateRuntimeCondition([]data.RuntimeCondition{before, existing(data.RuntimeWorkerScaledIn, v1.ConditionTrue), after}, cond)

		Expect(result).To(Equal([]data.RuntimeCondition{before, cond, after}))
	})
})

var _ = Describe("GetRuntimeCondition", func() {
	It("returns -1 and nil for nil conditions or a missing type", func() {
		index, cond := GetRuntimeCondition(nil, data.RuntimeMasterReady)
		Expect(index).To(Equal(-1))
		Expect(cond).To(BeNil())

		conditions := []data.RuntimeCondition{{Type: data.RuntimeWorkersReady}}
		index, cond = GetRuntimeCondition(conditions, data.RuntimeMasterReady)
		Expect(index).To(Equal(-1))
		Expect(cond).To(BeNil())
	})

	It("returns the index and a pointer into the slice for a present type", func() {
		conditions := []data.RuntimeCondition{{Type: data.RuntimeWorkersReady}, {Type: data.RuntimeMasterReady}}

		index, cond := GetRuntimeCondition(conditions, data.RuntimeMasterReady)

		Expect(index).To(Equal(1))
		Expect(cond).To(BeIdenticalTo(&conditions[1]))
	})
})
