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
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var _ = Describe("CreateSymlink", func() {
	var (
		dir        string
		mountPath  string
		targetPath string
	)

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		mountPath = filepath.Join(dir, "mount")
		Expect(os.Mkdir(mountPath, 0o755)).To(Succeed())
		targetPath = filepath.Join(dir, "target")
	})

	expectLinkTo := func(path, dest string) {
		info, err := os.Lstat(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode() & os.ModeSymlink).NotTo(BeZero())
		Expect(os.Readlink(path)).To(Equal(dest))
	}

	It("creates the symlink when the target path does not exist", func() {
		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
	})

	It("replaces an empty directory at the target path", func() {
		Expect(os.Mkdir(targetPath, 0o755)).To(Succeed())

		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
	})

	It("replaces an existing symlink that points elsewhere", func() {
		other := filepath.Join(dir, "other")
		Expect(os.Mkdir(other, 0o755)).To(Succeed())
		Expect(os.Symlink(other, targetPath)).To(Succeed())

		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
		Expect(other).To(BeADirectory())
	})

	It("replaces a dangling symlink at the target path", func() {
		Expect(os.Symlink(filepath.Join(dir, "gone"), targetPath)).To(Succeed())

		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
	})

	It("replaces a regular file at the target path", func() {
		Expect(os.WriteFile(targetPath, []byte("x"), 0o644)).To(Succeed())

		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
	})

	It("succeeds when the target path already links to the mount path", func() {
		Expect(os.Symlink(mountPath, targetPath)).To(Succeed())

		Expect(CreateSymlink(targetPath, mountPath)).To(Succeed())
		expectLinkTo(targetPath, mountPath)
	})

	It("returns Internal and keeps the directory when the target path is a non-empty directory", func() {
		Expect(os.Mkdir(targetPath, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(targetPath, "data"), []byte("x"), 0o644)).To(Succeed())

		err := CreateSymlink(targetPath, mountPath)
		Expect(err).To(HaveOccurred())
		Expect(status.Code(err)).To(Equal(codes.Internal))
		Expect(err.Error()).To(ContainSubstring("Failed to delete the target path"))
		Expect(filepath.Join(targetPath, "data")).To(BeARegularFile())
	})

	It("returns Internal when the parent of the target path does not exist", func() {
		targetPath = filepath.Join(dir, "missing", "target")

		err := CreateSymlink(targetPath, mountPath)
		Expect(err).To(HaveOccurred())
		Expect(status.Code(err)).To(Equal(codes.Internal))
		Expect(err.Error()).To(ContainSubstring("Failed to create symlink"))
	})

	It("returns Internal when the target path cannot be inspected", func() {
		file := filepath.Join(dir, "file")
		Expect(os.WriteFile(file, []byte("x"), 0o644)).To(Succeed())
		targetPath = filepath.Join(file, "target")

		err := CreateSymlink(targetPath, mountPath)
		Expect(err).To(HaveOccurred())
		Expect(status.Code(err)).To(Equal(codes.Internal))
		Expect(err.Error()).To(ContainSubstring("lstat " + targetPath))
		Expect(err.Error()).To(ContainSubstring("not a directory"))
	})
})

var _ = Describe("RemoveSymlink", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
	})

	It("removes a symlink and leaves the directory it points to", func() {
		mountPath := filepath.Join(dir, "mount")
		Expect(os.Mkdir(mountPath, 0o755)).To(Succeed())
		targetPath := filepath.Join(dir, "target")
		Expect(os.Symlink(mountPath, targetPath)).To(Succeed())

		removed, err := RemoveSymlink(targetPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(removed).To(BeTrue())
		_, err = os.Lstat(targetPath)
		Expect(os.IsNotExist(err)).To(BeTrue())
		Expect(mountPath).To(BeADirectory())
	})

	It("removes a dangling symlink", func() {
		targetPath := filepath.Join(dir, "target")
		Expect(os.Symlink(filepath.Join(dir, "gone"), targetPath)).To(Succeed())

		removed, err := RemoveSymlink(targetPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(removed).To(BeTrue())
		_, err = os.Lstat(targetPath)
		Expect(os.IsNotExist(err)).To(BeTrue())
	})

	It("leaves a directory in place and reports false", func() {
		targetPath := filepath.Join(dir, "target")
		Expect(os.Mkdir(targetPath, 0o755)).To(Succeed())

		removed, err := RemoveSymlink(targetPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(removed).To(BeFalse())
		Expect(targetPath).To(BeADirectory())
	})

	It("leaves a regular file in place and reports false", func() {
		targetPath := filepath.Join(dir, "target")
		Expect(os.WriteFile(targetPath, []byte("x"), 0o644)).To(Succeed())

		removed, err := RemoveSymlink(targetPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(removed).To(BeFalse())
		Expect(targetPath).To(BeARegularFile())
	})

	It("returns an error when the target path does not exist", func() {
		removed, err := RemoveSymlink(filepath.Join(dir, "missing"))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("lstat targetPath"))
		Expect(removed).To(BeFalse())
	})
})
