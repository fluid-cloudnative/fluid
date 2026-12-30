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
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type faultyFile struct {
	*os.File
	writeErr error
	closeErr error
}

func (f faultyFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.File.Write(p)
}

func (f faultyFile) Close() error {
	err := f.File.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return err
}

var _ = Describe("WriteTempFile", func() {
	It("should write data to a new file in the temporary directory", func() {
		tmpDir := GinkgoT().TempDir()
		GinkgoT().Setenv("TMPDIR", tmpDir)

		name, err := WriteTempFile("fluid-values.yaml", []byte("key: value\n"))
		Expect(err).NotTo(HaveOccurred())
		Expect(filepath.Dir(name)).To(Equal(tmpDir))
		Expect(filepath.Base(name)).To(HavePrefix("fluid-values.yaml"))

		content, err := os.ReadFile(name)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(content)).To(Equal("key: value\n"))
	})

	It("should return an error and an empty name when the temporary directory does not exist", func() {
		GinkgoT().Setenv("TMPDIR", filepath.Join(GinkgoT().TempDir(), "missing"))

		name, err := WriteTempFile("fluid-values.yaml", []byte("key: value\n"))
		Expect(err).To(HaveOccurred())
		Expect(name).To(BeEmpty())
	})

	Context("when writing or closing the file fails", func() {
		errWrite := errors.New("write failed")
		errClose := errors.New("close failed")

		DescribeTable("should remove the file and return the first error",
			func(writeErr, closeErr, expectedErr error) {
				f, err := os.CreateTemp(GinkgoT().TempDir(), "fluid-values.yaml")
				Expect(err).NotTo(HaveOccurred())

				name, err := writeAndClose(faultyFile{File: f, writeErr: writeErr, closeErr: closeErr}, f.Name(), []byte("key: value\n"))
				Expect(err).To(MatchError(expectedErr))
				Expect(name).To(BeEmpty())
				Expect(f.Name()).NotTo(BeAnExistingFile())
			},
			Entry("write fails", errWrite, nil, errWrite),
			Entry("close fails", nil, errClose, errClose),
			Entry("write and close fail", errWrite, errClose, errWrite),
		)
	})
})
