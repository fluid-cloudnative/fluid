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

package cacheruntime

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/utils/fake"
)

var _ = Describe("CacheRuntimeReconciler", func() {

	Describe("ControllerName", func() {
		It("should return the constant controller name", func() {
			r := &CacheRuntimeReconciler{}
			Expect(r.ControllerName()).To(Equal("CacheRuntimeController"))
		})
	})

	Describe("ManagedResource", func() {
		It("should return a CacheRuntime with correct TypeMeta", func() {
			r := &CacheRuntimeReconciler{}
			obj := r.ManagedResource()
			cacheRuntime, ok := obj.(*datav1alpha1.CacheRuntime)
			Expect(ok).To(BeTrue())
			Expect(cacheRuntime.Kind).To(Equal(datav1alpha1.CacheRuntimeKind))
			Expect(cacheRuntime.APIVersion).To(ContainSubstring(datav1alpha1.GroupVersion.Group))
		})
	})

	Describe("NewRuntimeReconciler", func() {
		It("should initialize reconciler with all required fields set", func() {
			s := runtime.NewScheme()
			fakeClient := fake.NewFakeClientWithScheme(s)
			log := ctrl.Log.WithName("test")
			recorder := record.NewFakeRecorder(10)

			r := NewRuntimeReconciler(fakeClient, log, s, recorder)
			Expect(r).NotTo(BeNil())
			Expect(r.Scheme).To(Equal(s))
			Expect(r.mutex).NotTo(BeNil())
			Expect(r.engines).NotTo(BeNil())
			Expect(r.RuntimeReconciler).NotTo(BeNil())
		})
	})

	Describe("Reconcile", func() {
		It("should return no error when the runtime is not found", func() {
			s := runtime.NewScheme()
			Expect(datav1alpha1.AddToScheme(s)).To(Succeed())
			r := NewRuntimeReconciler(fake.NewFakeClientWithScheme(s), fake.NullLogger(), s, record.NewFakeRecorder(10))

			req := ctrl.Request{
				NamespacedName: types.NamespacedName{Name: "missing", Namespace: "default"},
			}
			result, err := r.Reconcile(context.Background(), req)
			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(ctrl.Result{}))
		})

		It("should proceed past getRuntime when the runtime exists", func() {
			rt := &datav1alpha1.CacheRuntime{
				ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"},
			}
			s := runtime.NewScheme()
			Expect(datav1alpha1.AddToScheme(s)).To(Succeed())
			r := NewRuntimeReconciler(fake.NewFakeClientWithScheme(s, rt), fake.NullLogger(), s, record.NewFakeRecorder(10))

			req := ctrl.Request{
				NamespacedName: types.NamespacedName{Name: "test", Namespace: "default"},
			}
			// Reconcile proceeds past getRuntime, builds the engine, then waits
			// for a dataset to be bound.
			result, err := r.Reconcile(context.Background(), req)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).NotTo(BeZero())
		})
	})
})
