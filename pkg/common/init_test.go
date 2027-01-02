/*
Copyright 2027 The Fluid Authors.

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

package common

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	yamlv2 "gopkg.in/yaml.v2"
	"sigs.k8s.io/yaml"
)

// The runtime engines write chart values with sigs.k8s.io/yaml, which uses json tags,
// and the charts read lower-case keys such as .Values.initUsers.enabled.
var _ = Describe("Init container values", func() {
	type chartValues struct {
		InitUsers     InitUsers     `json:"initUsers" yaml:"initUsers"`
		InitPortCheck InitPortCheck `json:"initPortCheck" yaml:"initPortCheck"`
	}
	values := chartValues{
		InitUsers: InitUsers{
			ImageInfo:      ImageInfo{Image: "fluidcloudnative/init-users"},
			EnvUsers:       "1201:fluid-user-1:1201",
			Dir:            "/tmp/fluid/nonroot",
			Enabled:        true,
			EnvTieredPaths: "/dev/shm",
		},
		InitPortCheck: InitPortCheck{Enabled: true, PortsToCheck: "18000:18001"},
	}
	expectChartKeys := func(out map[string]map[string]interface{}) {
		gomega.Expect(out["initUsers"]).To(gomega.HaveKeyWithValue("enabled", true))
		gomega.Expect(out["initUsers"]).To(gomega.HaveKeyWithValue("envUsers", "1201:fluid-user-1:1201"))
		gomega.Expect(out["initUsers"]).To(gomega.HaveKeyWithValue("dir", "/tmp/fluid/nonroot"))
		gomega.Expect(out["initUsers"]).To(gomega.HaveKeyWithValue("envTieredPaths", "/dev/shm"))
		gomega.Expect(out["initUsers"]).To(gomega.HaveKeyWithValue("image", "fluidcloudnative/init-users"))
		gomega.Expect(out["initPortCheck"]).To(gomega.HaveKeyWithValue("enabled", true))
		gomega.Expect(out["initPortCheck"]).To(gomega.HaveKeyWithValue("portsToCheck", "18000:18001"))
	}

	It("uses the chart's keys when marshalled with sigs.k8s.io/yaml", func() {
		data, err := yaml.Marshal(values)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out := map[string]map[string]interface{}{}
		gomega.Expect(yaml.Unmarshal(data, &out)).To(gomega.Succeed())
		expectChartKeys(out)
	})

	It("keeps the same keys when marshalled with gopkg.in/yaml.v2", func() {
		data, err := yamlv2.Marshal(values)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		out := map[string]map[string]interface{}{}
		gomega.Expect(yamlv2.Unmarshal(data, &out)).To(gomega.Succeed())
		expectChartKeys(out)
	})
})
