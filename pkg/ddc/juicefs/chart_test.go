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

package juicefs

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/fluid-cloudnative/fluid/pkg/utils/security"
)

var _ = Describe("JuiceFS chart script launchers", func() {
	DescribeTable("executes escaped values with the declared launcher",
		func(templatePath string) {
			manifest, err := os.ReadFile(filepath.Join("..", "..", "..", templatePath))
			Expect(err).NotTo(HaveOccurred())

			launcherPattern := regexp.MustCompile(`command: \["([^"]+)", "/root/script/script.sh"\]`)
			matches := launcherPattern.FindStringSubmatch(string(manifest))
			Expect(matches).To(HaveLen(2))
			launcher := matches[1]
			Expect(launcher).To(Equal("bash"))
			if _, err := exec.LookPath(launcher); err != nil {
				Skip("Bash is not available")
			}

			input := "世界\n$HOME\x01"
			scriptPath := filepath.Join(GinkgoT().TempDir(), "script.sh")
			script := "#!/bin/bash\nprintf '%s\\0' " + security.EscapeBashStr(input) + "\n"
			Expect(os.WriteFile(scriptPath, []byte(script), 0600)).To(Succeed())

			command := exec.Command(launcher, scriptPath)
			output, err := command.CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), "launcher output: %s", output)
			Expect(string(output)).To(Equal(input + "\x00"))
		},
		Entry("worker", "charts/juicefs/templates/worker/statefulset.yaml"),
		Entry("fuse", "charts/juicefs/templates/fuse/daemonset.yaml"),
	)
})
