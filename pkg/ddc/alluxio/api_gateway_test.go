/*
Copyright 2021 The Fluid Authors.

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

package alluxio

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/utils/fake"
)

var _ = Describe("AlluxioEngine APIGateway related tests", Label("pkg.ddc.alluxio.api_gateway_test.go"), func() {
	const endpointFormat = "%s-master-0.%s:%d"

	buildEngineWithRestService := func(engineName, engineNamespace string, port int32) *AlluxioEngine {
		namespacedName := types.NamespacedName{Name: engineName, Namespace: engineNamespace}
		dataset, runtime := mockFluidObjectsForTests(namespacedName)
		engine := mockAlluxioEngineForTests(dataset, runtime)
		mockedObjects := mockAlluxioObjectsForTests(dataset, runtime, engine)

		svc := mockedObjects.Services[fmt.Sprintf("%s-master-0", engineName)]
		svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: "rest", Port: port})
		engine.Client = fake.NewFakeClientWithScheme(datav1alpha1.UnitTestScheme, svc)
		return engine
	}

	Describe("GetAPIGatewayStatus", func() {
		Context("when querying status in the default namespace", func() {
			It("should return the expected API gateway endpoint status", func() {
				engine := buildEngineWithRestService("fluid", "default", 8080)
				wantStatus := &datav1alpha1.APIGatewayStatus{
					Endpoint: fmt.Sprintf(endpointFormat, "fluid", "default", 8080),
				}

				got, err := engine.GetAPIGatewayStatus()
				Expect(err).NotTo(HaveOccurred())
				Expect(got).To(Equal(wantStatus))
			})
		})

		Context("when querying status in the fluid-system namespace", func() {
			It("should return the expected API gateway endpoint status", func() {
				engine := buildEngineWithRestService("demo", common.NamespaceFluidSystem, 80)
				wantStatus := &datav1alpha1.APIGatewayStatus{
					Endpoint: fmt.Sprintf(endpointFormat, "demo", common.NamespaceFluidSystem, 80),
				}

				got, err := engine.GetAPIGatewayStatus()
				Expect(err).NotTo(HaveOccurred())
				Expect(got).To(Equal(wantStatus))
			})
		})
	})

	// queryAPIGatewayEndpoint tests whether the Alluxio engine's queryAPIGatewayEndpoint method
	// correctly returns the API gateway access endpoint.
	// It uses two different test cases with varying engineName, engineNamespace, and port values,
	// and verifies that the generated endpoint string matches the expected format "%s-master-0.%s:%d".
	// The test cases cover both the default namespace and the system namespace scenarios.
	Describe("queryAPIGatewayEndpoint", func() {
		Context("when querying endpoint in the default namespace", func() {
			It("should return the formatted endpoint", func() {
				engine := buildEngineWithRestService("fluid", "default", 8080)
				wantEndpoint := fmt.Sprintf(endpointFormat, "fluid", "default", 8080)

				got, err := engine.queryAPIGatewayEndpoint()
				Expect(err).NotTo(HaveOccurred())
				Expect(got).To(Equal(wantEndpoint))
			})
		})

		Context("when querying endpoint in the fluid-system namespace", func() {
			It("should return the formatted endpoint", func() {
				engine := buildEngineWithRestService("demo", common.NamespaceFluidSystem, 80)
				wantEndpoint := fmt.Sprintf(endpointFormat, "demo", common.NamespaceFluidSystem, 80)

				got, err := engine.queryAPIGatewayEndpoint()
				Expect(err).NotTo(HaveOccurred())
				Expect(got).To(Equal(wantEndpoint))
			})
		})
	})
})
