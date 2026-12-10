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
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/fluid-cloudnative/fluid/pkg/common"
)

var _ = Describe("Metadata paths", func() {
	const (
		namespace   = "team-a"
		runtimeName = "demo"
	)

	var mountRoot string

	BeforeEach(func() {
		mountRoot = filepath.Join(GinkgoT().TempDir(), "K")
		GinkgoT().Setenv(MountRoot, mountRoot)
	})

	It("returns raw filesystem paths", func() {
		metadataRoot := filepath.Join(mountRoot, common.JuiceFSRuntime, namespace, runtimeName, ".meta")
		Expect(GetRuntimeRootMetadataPath(namespace, runtimeName, common.JuiceFSRuntime)).To(Equal(metadataRoot))
		Expect(GetRuntimeFuseMetadataPath(namespace, runtimeName, common.JuiceFSRuntime)).To(Equal(filepath.Join(metadataRoot, "fuse")))
		Expect(GetMetadataFuseLabelFileInMetadataPath(namespace, runtimeName, common.JuiceFSRuntime)).To(Equal(filepath.Join(metadataRoot, "fuse", MetaDataFuseLabelFileName)))
	})

	It("loads the FUSE generation from a non-ASCII mount root", func() {
		labelPath := GetMetadataFuseLabelFileInMetadataPath(namespace, runtimeName, common.JuiceFSRuntime)
		Expect(os.MkdirAll(filepath.Dir(labelPath), 0750)).To(Succeed())
		contents := fmt.Sprintf("%s=\"1\"\n", common.LabelRuntimeFuseGeneration)
		Expect(os.WriteFile(labelPath, []byte(contents), 0600)).To(Succeed())

		generation, err := LoadCurrentFuseGenerationFromMeta(namespace, runtimeName, common.JuiceFSRuntime)
		Expect(err).NotTo(HaveOccurred())
		Expect(generation).To(Equal("1"))
	})
})
