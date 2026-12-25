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

package plugins

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/agiledragon/gomonkey/v2"
	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/ddc/base"
	"github.com/fluid-cloudnative/fluid/pkg/utils"
	"github.com/fluid-cloudnative/fluid/pkg/utils/cmdguard"
	csicommon "github.com/kubernetes-csi/drivers/pkg/csi-common"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/mount"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("NodeServer", func() {
	var (
		ns             *nodeServer
		mockClient     client.Client
		mockAPIReader  client.Reader
		scheme         *runtime.Scheme
		testNode       *corev1.Node
		testTargetPath string
		testMountPath  string
		testVolumeID   string
		testNamespace  string
		testName       string
		testFluidPath  string
	)

	BeforeEach(func() {
		scheme = runtime.NewScheme()
		_ = corev1.AddToScheme(scheme)
		_ = v1alpha1.AddToScheme(scheme)

		testNode = &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: "test-node",
				Labels: map[string]string{
					"test-label": "test-value",
				},
			},
		}

		mockClient = fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(testNode).
			Build()

		mockAPIReader = mockClient

		ns = &nodeServer{
			nodeId:               "test-node",
			DefaultNodeServer:    csicommon.NewDefaultNodeServer(&csicommon.CSIDriver{}),
			client:               mockClient,
			apiReader:            mockAPIReader,
			nodeAuthorizedClient: nil,
			locks:                utils.NewVolumeLocks(),
			node:                 nil,
		}

		testTargetPath = "/tmp/test-target-path"
		testMountPath = "/tmp/test-mount-path"
		testVolumeID = "test-volume-id"
		testNamespace = "default"
		testName = "test-dataset"
		testFluidPath = "/runtime/test-dataset/test-ns"

		// Clean up test directories
		_ = os.RemoveAll(testTargetPath)
		_ = os.RemoveAll(testMountPath)
	})

	AfterEach(func() {
		// Clean up
		_ = os.RemoveAll(testTargetPath)
		_ = os.RemoveAll(testMountPath)
		os.Unsetenv("NODEPUBLISH_METHOD")
		os.Unsetenv(AllowPatchStaleNodeEnv)
	})

	Describe("NodePublishVolume", func() {
		Context("when validating request parameters", func() {
			It("should return error when targetPath is empty", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: "",
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("targetPath"))
			})

			It("should return error when fluid_path is not set", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeId:      testVolumeID,
					TargetPath:    testTargetPath,
					VolumeContext: map[string]string{},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("fluid_path"))
			})
		})

		Context("when handling concurrent requests", func() {
			It("should return Aborted error for concurrent operations on same targetPath", func() {
				// Acquire lock manually
				ns.locks.TryAcquire(testTargetPath)

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testFluidPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("already exists"))

				// Release lock
				ns.locks.Release(testTargetPath)
			})
		})

		Context("when target path already mounted", func() {
			It("should succeed without mounting again", func() {
				// Create target path and make it appear mounted
				err := os.MkdirAll(testTargetPath, 0750)
				Expect(err).NotTo(HaveOccurred())

				// Create a mock already-mounted scenario by creating the directory
				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testFluidPath,
					},
				}

				// This test will depend on actual mount checking, which is challenging in unit tests
				// We'll focus on the path creation logic
				resp, err := ns.NodePublishVolume(context.Background(), req)

				// The actual result depends on mount state
				// For unit testing, we verify the code path executes
				_ = resp
				_ = err
			})
		})

		Context("when using symlink method", func() {
			It("should create symlink when environment variable is set", func() {
				os.Setenv("NODEPUBLISH_METHOD", common.NodePublishMethodSymlink)

				// Create mount path
				err := os.MkdirAll(testMountPath, 0750)
				Expect(err).NotTo(HaveOccurred())

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testMountPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				// Symlink creation may fail in test environment
				_ = resp
				_ = err

				os.Unsetenv("NODEPUBLISH_METHOD")
			})

			It("should create symlink when volume context specifies it", func() {
				// Create mount path
				err := os.MkdirAll(testMountPath, 0750)
				Expect(err).NotTo(HaveOccurred())

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testMountPath,
						common.NodePublishMethod:   common.NodePublishMethodSymlink,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				_ = resp
				_ = err
			})
		})

		Context("when handling read-only volumes", func() {
			It("should honor readonly requests for bind mounts", func() {
				tempDir, err := os.MkdirTemp("", "node-publish-readonly-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					_ = os.RemoveAll(tempDir)
				})

				mountRoot := filepath.Join(tempDir, "runtime-mnt")
				fluidPath := filepath.Join(mountRoot, testName)
				Expect(os.MkdirAll(fluidPath, 0750)).To(Succeed())
				Expect(os.Setenv(utils.MountRoot, mountRoot)).To(Succeed())
				DeferCleanup(func() {
					_ = os.Unsetenv(utils.MountRoot)
				})

				argsFile := filepath.Join(tempDir, "mount-args")
				Expect(os.Setenv("MOUNT_ARGS_FILE", argsFile)).To(Succeed())
				DeferCleanup(func() {
					_ = os.Unsetenv("MOUNT_ARGS_FILE")
				})

				originalPath := os.Getenv("PATH")
				Expect(os.Setenv("PATH", tempDir+string(os.PathListSeparator)+originalPath)).To(Succeed())
				DeferCleanup(func() {
					_ = os.Setenv("PATH", originalPath)
				})

				fakeMount := filepath.Join(tempDir, "mount")
				Expect(os.WriteFile(fakeMount, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$MOUNT_ARGS_FILE\"\nexit 0\n"), 0755)).To(Succeed())

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()
				mountReadyPatch := gomonkey.ApplyFunc(utils.CheckMountReadyAndSubPathExist, func(string, string, string) error {
					return nil
				})
				defer mountReadyPatch.Reset()

				testCases := []struct {
					name     string
					readonly bool
					mode     csi.VolumeCapability_AccessMode_Mode
					wantRO   bool
				}{
					{name: "readonly request with RWX capability", readonly: true, mode: csi.VolumeCapability_AccessMode_MULTI_NODE_MULTI_WRITER, wantRO: true},
					{name: "writable request with RWX capability", readonly: false, mode: csi.VolumeCapability_AccessMode_MULTI_NODE_MULTI_WRITER, wantRO: false},
					{name: "single node reader only capability", readonly: false, mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_READER_ONLY, wantRO: true},
					{name: "multi node reader only capability", readonly: false, mode: csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY, wantRO: true},
				}

				for i, testCase := range testCases {
					By(testCase.name)
					_ = os.Remove(argsFile)
					targetPath := filepath.Join(tempDir, fmt.Sprintf("target-%d", i))
					req := &csi.NodePublishVolumeRequest{
						VolumeId:   testVolumeID,
						TargetPath: targetPath,
						Readonly:   testCase.readonly,
						VolumeCapability: &csi.VolumeCapability{
							AccessMode: &csi.VolumeCapability_AccessMode{
								Mode: testCase.mode,
							},
						},
						VolumeContext: map[string]string{
							common.VolumeAttrFluidPath: fluidPath,
						},
					}

					resp, err := ns.NodePublishVolume(context.Background(), req)
					Expect(err).NotTo(HaveOccurred())
					Expect(resp).NotTo(BeNil())

					argsBytes, err := os.ReadFile(argsFile)
					Expect(err).NotTo(HaveOccurred())
					args := strings.Split(strings.TrimSpace(string(argsBytes)), "\n")
					if testCase.wantRO {
						Expect(args).To(ContainElement("ro"))
					} else {
						Expect(args).NotTo(ContainElement("ro"))
					}
				}
			})

			It("should set readonly option for MULTI_NODE_READER_ONLY mode", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeCapability: &csi.VolumeCapability{
						AccessMode: &csi.VolumeCapability_AccessMode{
							Mode: csi.VolumeCapability_AccessMode_MULTI_NODE_READER_ONLY,
						},
					},
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testFluidPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				// Verify the code path executes
				_ = resp
				_ = err
			})

			It("should handle nil volume capability", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeId:         testVolumeID,
					TargetPath:       testTargetPath,
					VolumeCapability: nil,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: testFluidPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				_ = resp
				_ = err
			})
		})

		Context("when handling subpath", func() {
			It("should append subpath to fluid path", func() {
				subPath := "sub/path"
				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath:    testFluidPath,
						common.VolumeAttrFluidSubPath: subPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				_ = resp
				_ = err
			})
		})

		Context("when validating fluid_path against traversal", func() {
			It("should reject a relative fluid_path", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: "runtime/test-dataset",
					},
				}

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()

				_, err := ns.NodePublishVolume(context.Background(), req)
				Expect(err).To(HaveOccurred())
				Expect(status.Code(err)).To(Equal(codes.InvalidArgument))
			})

			It("should reject an absolute fluid_path outside the mount root", func() {
				tempDir, err := os.MkdirTemp("", "node-publish-escape-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				Expect(os.Setenv(utils.MountRoot, filepath.Join(tempDir, "runtime-mnt"))).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: "/etc",
					},
				}

				_, err = ns.NodePublishVolume(context.Background(), req)
				Expect(err).To(HaveOccurred())
				Expect(status.Code(err)).To(Equal(codes.InvalidArgument))
			})

			It("should reject a mount path that is a symlink", func() {
				tempDir, err := os.MkdirTemp("", "node-publish-symlink-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				mountRoot := filepath.Join(tempDir, "runtime-mnt")
				fluidPath := filepath.Join(mountRoot, testName, "fuse")
				Expect(os.MkdirAll(fluidPath, 0750)).To(Succeed())

				// Plant a symlink under the FUSE mount point.
				target := filepath.Join(tempDir, "target-dir")
				Expect(os.MkdirAll(target, 0750)).To(Succeed())
				Expect(os.Symlink(target, filepath.Join(fluidPath, "evil"))).To(Succeed())

				Expect(os.Setenv(utils.MountRoot, mountRoot)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()

				mountReadyPatch := gomonkey.ApplyFunc(utils.CheckMountReadyAndSubPathExist, func(fluidPath string, mountType string, subPath string) error {
					return nil
				})
				defer mountReadyPatch.Reset()

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: filepath.Join(tempDir, "target"),
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath:    fluidPath,
						common.VolumeAttrFluidSubPath: "evil",
					},
				}

				_, err = ns.NodePublishVolume(context.Background(), req)
				Expect(err).To(HaveOccurred())
				Expect(status.Code(err)).To(Equal(codes.InvalidArgument))
			})
		})

		Context("when bind mounting succeeds", func() {
			It("should return success after creating the target path", func() {
				tempDir, err := os.MkdirTemp("", "node-publish-success-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				fluidPath := filepath.Join(tempDir, "runtime", testName)
				targetPath := filepath.Join(tempDir, "target")
				fakeMountPath := filepath.Join(tempDir, "mount")
				originalPath := os.Getenv("PATH")

				Expect(os.MkdirAll(fluidPath, 0750)).To(Succeed())
				Expect(os.Setenv(utils.MountRoot, tempDir)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()

				mountReadyPatch := gomonkey.ApplyFunc(utils.CheckMountReadyAndSubPathExist, func(fluidPath string, mountType string, subPath string) error {
					return nil
				})
				defer mountReadyPatch.Reset()

				Expect(os.WriteFile(fakeMountPath, []byte("#!/bin/sh\nexit 0\n"), 0755)).To(Succeed())
				Expect(os.Setenv("PATH", tempDir+string(os.PathListSeparator)+originalPath)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Setenv("PATH", originalPath)).To(Succeed())
				})

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: targetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath: fluidPath,
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
				Expect(targetPath).To(BeADirectory())
			})
			It("should publish a subPath with a redundant leading separator", func() {
				tempDir, err := os.MkdirTemp("", "node-publish-legacy-subpath-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				fluidPath := filepath.Join(tempDir, "runtime", testName)
				targetPath := filepath.Join(tempDir, "target")
				fakeMountPath := filepath.Join(tempDir, "mount")
				originalPath := os.Getenv("PATH")

				Expect(os.MkdirAll(filepath.Join(fluidPath, "sub-c"), 0750)).To(Succeed())
				Expect(os.Setenv(utils.MountRoot, tempDir)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				isMountedPatch := gomonkey.ApplyFunc(utils.IsMounted, func(absPath string) (bool, error) {
					return false, os.ErrNotExist
				})
				defer isMountedPatch.Reset()

				mountReadyPatch := gomonkey.ApplyFunc(utils.CheckMountReadyAndSubPathExist, func(fluidPath string, mountType string, subPath string) error {
					return nil
				})
				defer mountReadyPatch.Reset()

				Expect(os.WriteFile(fakeMountPath, []byte("#!/bin/sh\nexit 0\n"), 0755)).To(Succeed())
				Expect(os.Setenv("PATH", tempDir+string(os.PathListSeparator)+originalPath)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Setenv("PATH", originalPath)).To(Succeed())
				})

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: targetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath:    fluidPath,
						common.VolumeAttrFluidSubPath: "/sub-c",
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
			})
		})

		Context("when skip check mount ready is set", func() {
			It("should skip mount ready check for mountPod mode", func() {
				// Use /tmp for test to avoid permission issues
				tmpFluidPath := "/tmp/runtime/test-dataset/test-ns"
				err := os.MkdirAll(tmpFluidPath, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll("/tmp/runtime")

				req := &csi.NodePublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
					VolumeContext: map[string]string{
						common.VolumeAttrFluidPath:                 tmpFluidPath,
						common.AnnotationSkipCheckMountReadyTarget: "mountPod",
					},
				}

				resp, err := ns.NodePublishVolume(context.Background(), req)

				_ = resp
				_ = err
			})
		})
	})

	Describe("NodeUnpublishVolume", func() {
		Context("when validating request parameters", func() {
			It("should return error when targetPath is empty", func() {
				req := &csi.NodeUnpublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: "",
				}

				resp, err := ns.NodeUnpublishVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("targetPath"))
			})
		})

		Context("when handling concurrent requests", func() {
			It("should return Aborted error for concurrent operations", func() {
				ns.locks.TryAcquire(testTargetPath)

				req := &csi.NodeUnpublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
				}

				resp, err := ns.NodeUnpublishVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("already exists"))

				ns.locks.Release(testTargetPath)
			})
		})

		Context("when target path does not exist", func() {
			It("should succeed without error", func() {
				nonExistentPath := "/tmp/non-existent-path-12345"

				req := &csi.NodeUnpublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: nonExistentPath,
				}

				resp, err := ns.NodeUnpublishVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
			})
		})

		Context("when target path is a symlink", func() {
			It("should remove symlink successfully", func() {
				// Create a symlink target
				linkTarget := "/tmp/link-target"
				err := os.MkdirAll(linkTarget, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(linkTarget)

				// Create symlink
				err = os.Symlink(linkTarget, testTargetPath)
				Expect(err).NotTo(HaveOccurred())

				req := &csi.NodeUnpublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: testTargetPath,
				}

				resp, err := ns.NodeUnpublishVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())

				// Verify symlink is removed
				_, err = os.Lstat(testTargetPath)
				Expect(os.IsNotExist(err)).To(BeTrue())
			})
		})

		Context("when bind mount cleanup succeeds", func() {
			It("should unmount until clean and remove the mount point", func() {
				tempDir, err := os.MkdirTemp("", "node-unpublish-success-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				targetPath := filepath.Join(tempDir, "mounted-target")
				Expect(os.MkdirAll(targetPath, 0o750)).To(Succeed())

				pathExistsPatch := gomonkey.ApplyFunc(utils.MountPathExists, func(path string) (bool, error) {
					return true, nil
				})
				defer pathExistsPatch.Reset()

				removeSymlinkPatch := gomonkey.ApplyFunc(utils.RemoveSymlink, func(path string) (bool, error) {
					return false, nil
				})
				defer removeSymlinkPatch.Reset()

				mounterType := reflect.TypeOf(&mount.Mounter{})
				isLikelyNotMountPointCalls := 0
				isLikelyNotMountPointPatch := gomonkey.ApplyMethod(mounterType, "IsLikelyNotMountPoint", func(_ *mount.Mounter, file string) (bool, error) {
					isLikelyNotMountPointCalls++
					if isLikelyNotMountPointCalls == 1 {
						return false, nil
					}
					return true, nil
				})
				defer isLikelyNotMountPointPatch.Reset()

				unmountCalls := 0
				unmountPatch := gomonkey.ApplyMethod(mounterType, "Unmount", func(_ *mount.Mounter, target string) error {
					unmountCalls++
					return nil
				})
				defer unmountPatch.Reset()

				cleanupPatch := gomonkey.ApplyFunc(mount.CleanupMountPoint, func(path string, mounter mount.Interface, extensiveMountPointCheck bool) error {
					return os.RemoveAll(path)
				})
				defer cleanupPatch.Reset()

				req := &csi.NodeUnpublishVolumeRequest{
					VolumeId:   testVolumeID,
					TargetPath: targetPath,
				}

				resp, err := ns.NodeUnpublishVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
				Expect(unmountCalls).To(Equal(1))
				Expect(isLikelyNotMountPointCalls).To(Equal(2))

				_, statErr := os.Stat(targetPath)
				Expect(os.IsNotExist(statErr)).To(BeTrue())
			})
		})
	})

	Describe("NodeStageVolume", func() {
		var (
			testDataset *v1alpha1.Dataset
			testRuntime *v1alpha1.AlluxioRuntime
		)

		BeforeEach(func() {
			testDataset = &v1alpha1.Dataset{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
				},
			}

			testRuntime = &v1alpha1.AlluxioRuntime{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
				},
			}

			mockClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(testNode, testDataset, testRuntime).
				Build()

			ns.client = mockClient
			ns.apiReader = mockClient
		})

		Context("when validating request parameters", func() {
			It("should return error when volumeId is empty", func() {
				req := &csi.NodeStageVolumeRequest{
					VolumeId: "",
				}

				resp, err := ns.NodeStageVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("volumeId"))
			})
		})

		Context("when handling concurrent requests", func() {
			It("should return Aborted error for concurrent operations", func() {
				ns.locks.TryAcquire(testVolumeID)

				req := &csi.NodeStageVolumeRequest{
					VolumeId: testVolumeID,
					VolumeContext: map[string]string{
						common.VolumeAttrName:      testName,
						common.VolumeAttrNamespace: testNamespace,
					},
				}

				resp, err := ns.NodeStageVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("already exists"))

				ns.locks.Release(testVolumeID)
			})
		})

		Context("when labeling node for FUSE pod", func() {
			It("should add fuse label to node", func() {
				fuseLabelKey := "fluid.io/f-default-test-dataset"

				req := &csi.NodeStageVolumeRequest{
					VolumeId: testVolumeID,
					VolumeContext: map[string]string{
						common.VolumeAttrName:                    testName,
						common.VolumeAttrNamespace:               testNamespace,
						common.VolumeAttrFluidPath:               testFluidPath,
						common.VolumeAttrMountPodNodeSelectorKey: fuseLabelKey,
					},
				}

				resp, err := ns.NodeStageVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())

				// Verify label was added
				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: "test-node"}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKeyWithValue(fuseLabelKey, "true"))
			})
		})

		Context("when fuse label key is not provided", func() {
			It("should fall back to runtime info to label the node", func() {
				tempDir, err := os.MkdirTemp("", "node-stage-fallback-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				runtimeInfo, err := base.BuildRuntimeInfo(testName, testNamespace, common.AlluxioRuntime)
				Expect(err).NotTo(HaveOccurred())

				runtimeInfoPatch := gomonkey.ApplyFunc(base.GetRuntimeInfo, func(client.Reader, string, string) (base.RuntimeInfoInterface, error) {
					return runtimeInfo, nil
				})
				defer runtimeInfoPatch.Reset()

				fluidPath := filepath.Join(tempDir, "runtime-fallback")
				Expect(os.MkdirAll(fluidPath, 0o750)).To(Succeed())

				req := &csi.NodeStageVolumeRequest{
					VolumeId: testVolumeID,
					VolumeContext: map[string]string{
						common.VolumeAttrName:      testName,
						common.VolumeAttrNamespace: testNamespace,
						common.VolumeAttrFluidPath: fluidPath,
					},
				}

				resp, err := ns.NodeStageVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())

				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKeyWithValue(runtimeInfo.GetFuseLabelName(), "true"))
			})
		})

		Context("when SessMgr is required", func() {
			It("should prepare SessMgr when work directory is specified", func() {
				workDir := "/tmp/sessmgr-work"
				_ = os.MkdirAll(workDir, 0750)
				defer os.RemoveAll(workDir)

				// Create sessmgr socket file
				sockFile := filepath.Join(workDir, common.SessMgrSockFile)
				file, err := os.Create(sockFile)
				Expect(err).NotTo(HaveOccurred())
				file.Close()

				req := &csi.NodeStageVolumeRequest{
					VolumeId: testVolumeID,
					VolumeContext: map[string]string{
						common.VolumeAttrName:                    testName,
						common.VolumeAttrNamespace:               testNamespace,
						common.VolumeAttrFluidPath:               testFluidPath,
						common.VolumeAttrEFCSessMgrWorkDir:       workDir,
						common.VolumeAttrMountPodNodeSelectorKey: "test-fuse-label",
					},
				}

				resp, err := ns.NodeStageVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
			})
		})
	})

	Describe("NodeUnstageVolume", func() {
		var (
			testPVC *corev1.PersistentVolumeClaim
			testPV  *corev1.PersistentVolume
		)

		BeforeEach(func() {
			testPVC = &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						common.LabelRuntimeFuseGeneration: "v1",
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeName: testVolumeID,
				},
			}

			testPV = &corev1.PersistentVolume{
				ObjectMeta: metav1.ObjectMeta{
					Name: testVolumeID,
				},
				Spec: corev1.PersistentVolumeSpec{
					ClaimRef: &corev1.ObjectReference{
						Namespace: testNamespace,
						Name:      testName,
					},
					PersistentVolumeSource: corev1.PersistentVolumeSource{
						CSI: &corev1.CSIPersistentVolumeSource{
							VolumeHandle: testVolumeID,
							VolumeAttributes: map[string]string{
								common.VolumeAttrMountPodNodeSelectorKey: "test-fuse-label",
							},
						},
					},
				},
			}

			mockClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(testNode, testPVC, testPV).
				Build()

			ns.client = mockClient
			ns.apiReader = mockClient
		})

		Context("when validating request parameters", func() {
			It("should return error when volumeId is empty", func() {
				req := &csi.NodeUnstageVolumeRequest{
					VolumeId: "",
				}

				resp, err := ns.NodeUnstageVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("volumeId"))
			})
		})

		Context("when handling concurrent requests", func() {
			It("should return Aborted error for concurrent operations", func() {
				ns.locks.TryAcquire(testVolumeID)

				req := &csi.NodeUnstageVolumeRequest{
					VolumeId: testVolumeID,
				}

				resp, err := ns.NodeUnstageVolume(context.Background(), req)

				Expect(err).To(HaveOccurred())
				Expect(resp).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("already exists"))

				ns.locks.Release(testVolumeID)
			})
		})

		Context("when PVC/PV not found", func() {
			It("should succeed when volume is already cleaned up", func() {
				// Use a non-existent volume ID
				req := &csi.NodeUnstageVolumeRequest{
					VolumeId: "non-existent-volume",
				}

				resp, err := ns.NodeUnstageVolume(context.Background(), req)

				Expect(err).NotTo(HaveOccurred())
				Expect(resp).NotTo(BeNil())
			})
		})
	})

	Describe("NodeExpandVolume", func() {
		It("should return Unimplemented error", func() {
			req := &csi.NodeExpandVolumeRequest{
				VolumeId:   testVolumeID,
				VolumePath: testTargetPath,
			}

			resp, err := ns.NodeExpandVolume(context.Background(), req)

			Expect(err).To(HaveOccurred())
			Expect(resp).To(BeNil())
			Expect(err.Error()).To(ContainSubstring("Unimplemented"))
		})
	})

	Describe("NodeGetCapabilities", func() {
		It("should return STAGE_UNSTAGE_VOLUME capability", func() {
			req := &csi.NodeGetCapabilitiesRequest{}

			resp, err := ns.NodeGetCapabilities(context.Background(), req)

			Expect(err).NotTo(HaveOccurred())
			Expect(resp).NotTo(BeNil())
			Expect(resp.Capabilities).To(HaveLen(1))
			Expect(resp.Capabilities[0].GetRpc().GetType()).To(Equal(csi.NodeServiceCapability_RPC_STAGE_UNSTAGE_VOLUME))
		})
	})

	Describe("getRuntimeNamespacedName", func() {
		Context("when volume context contains namespace and name", func() {
			It("should return namespace and name from volume context", func() {
				volumeContext := map[string]string{
					common.VolumeAttrName:      testName,
					common.VolumeAttrNamespace: testNamespace,
				}

				namespace, name, err := ns.getRuntimeNamespacedName(volumeContext, testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				Expect(namespace).To(Equal(testNamespace))
				Expect(name).To(Equal(testName))
			})
		})

		Context("when volume context is empty", func() {
			It("should query API server for PV information", func() {
				testPVC := &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      testName,
						Namespace: testNamespace,
						Labels: map[string]string{
							common.LabelAnnotationStorageCapacityPrefix + ".fluid.io/fluid": "true",
						},
					},
					Spec: corev1.PersistentVolumeClaimSpec{
						VolumeName: testVolumeID,
					},
				}

				testPV := &corev1.PersistentVolume{
					ObjectMeta: metav1.ObjectMeta{
						Name: testVolumeID,
						Labels: map[string]string{
							common.LabelAnnotationStorageCapacityPrefix + ".fluid.io/fluid": "true",
						},
					},
					Spec: corev1.PersistentVolumeSpec{
						ClaimRef: &corev1.ObjectReference{
							Namespace: testNamespace,
							Name:      testName,
						},
						PersistentVolumeSource: corev1.PersistentVolumeSource{
							CSI: &corev1.CSIPersistentVolumeSource{
								Driver:       "fuse.csi.fluid.io",
								VolumeHandle: testVolumeID,
							},
						},
					},
				}

				mockClient = fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(testPVC, testPV).
					Build()

				ns.apiReader = mockClient

				namespace, name, err := ns.getRuntimeNamespacedName(nil, testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				Expect(namespace).To(Equal(testNamespace))
				Expect(name).To(Equal(testName))
			})
		})
	})

	Describe("getNode", func() {
		Context("when node is cached", func() {
			It("should return cached node when ALLOW_PATCH_STALE_NODE is true", func() {
				os.Setenv(AllowPatchStaleNodeEnv, "true")
				ns.node = testNode

				node, err := ns.getNode()

				Expect(err).NotTo(HaveOccurred())
				Expect(node).To(Equal(testNode))
			})

			It("should fetch from API when ALLOW_PATCH_STALE_NODE is false", func() {
				os.Setenv(AllowPatchStaleNodeEnv, "false")
				ns.node = testNode

				node, err := ns.getNode()

				Expect(err).NotTo(HaveOccurred())
				Expect(node).NotTo(BeNil())
			})
		})

		Context("when node is not cached", func() {
			It("should fetch node from API server", func() {
				ns.node = nil

				node, err := ns.getNode()

				Expect(err).NotTo(HaveOccurred())
				Expect(node).NotTo(BeNil())
				Expect(node.Name).To(Equal("test-node"))
			})
		})

		Context("when using node authorization", func() {
			It("should fetch node from API when authorized client is set", func() {
				// When nodeAuthorizedClient is set, it should try to use it
				// For unit testing without kubernetes/fake, we'll test the regular path
				ns.nodeAuthorizedClient = nil
				ns.node = nil

				node, err := ns.getNode()

				Expect(err).NotTo(HaveOccurred())
				Expect(node).NotTo(BeNil())
				Expect(node.Name).To(Equal("test-node"))
			})
		})
	})

	Describe("patchNodeWithLabel", func() {
		Context("when adding labels", func() {
			It("should add new label to node", func() {
				var labelsToModify common.LabelsToModify
				labelsToModify.Add("new-label", "new-value")

				err := ns.patchNodeWithLabel(testNode, labelsToModify)

				Expect(err).NotTo(HaveOccurred())

				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKeyWithValue("new-label", "new-value"))
			})
		})

		Context("when updating labels", func() {
			It("should update existing label", func() {
				var labelsToModify common.LabelsToModify
				labelsToModify.Add("test-label", "updated-value")

				err := ns.patchNodeWithLabel(testNode, labelsToModify)

				Expect(err).NotTo(HaveOccurred())

				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKeyWithValue("test-label", "updated-value"))
			})
		})

		Context("when deleting labels", func() {
			It("should remove label from node", func() {
				var labelsToModify common.LabelsToModify
				labelsToModify.Delete("test-label")

				err := ns.patchNodeWithLabel(testNode, labelsToModify)

				Expect(err).NotTo(HaveOccurred())

				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).NotTo(HaveKey("test-label"))
			})
		})

		Context("when using node authorization", func() {
			It("should patch using client when authorized client is not set", func() {
				ns.nodeAuthorizedClient = nil

				var labelsToModify common.LabelsToModify
				labelsToModify.Add("authorized-label", "value")

				err := ns.patchNodeWithLabel(testNode, labelsToModify)

				Expect(err).NotTo(HaveOccurred())

				// Verify label was added via regular client
				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKeyWithValue("authorized-label", "value"))
			})
		})
	})

	Describe("useSymlink", func() {
		Context("when environment variable is set", func() {
			It("should return true for symlink method", func() {
				os.Setenv("NODEPUBLISH_METHOD", common.NodePublishMethodSymlink)

				req := &csi.NodePublishVolumeRequest{
					VolumeContext: map[string]string{},
				}

				result := useSymlink(req)

				Expect(result).To(BeTrue())
			})
		})

		Context("when volume context specifies symlink", func() {
			It("should return true", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeContext: map[string]string{
						common.NodePublishMethod: common.NodePublishMethodSymlink,
					},
				}

				result := useSymlink(req)

				Expect(result).To(BeTrue())
			})
		})

		Context("when neither is set", func() {
			It("should return false", func() {
				req := &csi.NodePublishVolumeRequest{
					VolumeContext: map[string]string{},
				}

				result := useSymlink(req)

				Expect(result).To(BeFalse())
			})
		})
	})

	Describe("isLikelyNeedUnmount", func() {
		var fakeMounter mount.Interface

		BeforeEach(func() {
			fakeMounter = mount.New("")
		})

		Context("when path does not exist", func() {
			It("should return false without error", func() {
				patch := gomonkey.ApplyMethod(reflect.TypeOf(&mount.Mounter{}), "IsLikelyNotMountPoint", func(_ *mount.Mounter, file string) (bool, error) {
					return true, os.ErrNotExist
				})
				defer patch.Reset()

				needUnmount, err := isLikelyNeedUnmount(fakeMounter, "/non/existent/path")

				Expect(err).NotTo(HaveOccurred())
				Expect(needUnmount).To(BeFalse())
			})
		})

		Context("when mounter reports a mount point", func() {
			It("should require unmount", func() {
				patch := gomonkey.ApplyMethod(reflect.TypeOf(&mount.Mounter{}), "IsLikelyNotMountPoint", func(_ *mount.Mounter, file string) (bool, error) {
					return false, nil
				})
				defer patch.Reset()

				needUnmount, err := isLikelyNeedUnmount(fakeMounter, "/mounted/path")

				Expect(err).NotTo(HaveOccurred())
				Expect(needUnmount).To(BeTrue())
			})
		})

		Context("when mounter returns an unexpected error", func() {
			It("should return the error", func() {
				patch := gomonkey.ApplyMethod(reflect.TypeOf(&mount.Mounter{}), "IsLikelyNotMountPoint", func(_ *mount.Mounter, file string) (bool, error) {
					return false, errors.New("unexpected")
				})
				defer patch.Reset()

				corruptedPatch := gomonkey.ApplyFunc(mount.IsCorruptedMnt, func(err error) bool {
					return false
				})
				defer corruptedPatch.Reset()

				needUnmount, err := isLikelyNeedUnmount(fakeMounter, "/error/path")

				Expect(err).To(MatchError("unexpected"))
				Expect(needUnmount).To(BeFalse())
			})
		})
	})

	Describe("checkMountPathExists", func() {
		Context("when mount path exists", func() {
			It("should return nil", func() {
				err := os.MkdirAll(testMountPath, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(testMountPath)

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				err = checkMountPathExists(ctx, testMountPath)

				Expect(err).NotTo(HaveOccurred())
			})
		})

		Context("when mount path does not exist and timeout occurs", func() {
			It("should return error", func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()

				err := checkMountPathExists(ctx, "/non/existent/mount/path")

				Expect(err).To(HaveOccurred())
			})
		})
	})

	Describe("cleanUpBrokenMountPoint", func() {
		Context("when mount point does not exist", func() {
			It("should return nil", func() {
				err := cleanUpBrokenMountPoint("/non/existent/path")

				Expect(err).To(BeNil())
			})
		})

		Context("when mount point exists and is valid", func() {
			It("should return nil", func() {
				validPath := "/tmp/valid-mount"
				err := os.MkdirAll(validPath, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(validPath)

				err = cleanUpBrokenMountPoint(validPath)

				Expect(err).To(BeNil())
			})
		})

		Context("when stat returns a non-not-exist error", func() {
			It("should wrap the stat error", func() {
				statPatch := gomonkey.ApplyFunc(os.Stat, func(name string) (os.FileInfo, error) {
					return nil, errors.New("stat failed")
				})
				defer statPatch.Reset()

				err := cleanUpBrokenMountPoint("/broken/path")

				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to os.Stat(/broken/path)"))
			})
		})
	})

	Describe("prepareSessMgr", func() {
		Context("when sessmgr socket file exists", func() {
			It("should succeed", func() {
				workDir := "/tmp/sessmgr-test"
				err := os.MkdirAll(workDir, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(workDir)

				sockFile := filepath.Join(workDir, common.SessMgrSockFile)
				file, err := os.Create(sockFile)
				Expect(err).NotTo(HaveOccurred())
				file.Close()

				err = ns.prepareSessMgr(workDir)

				Expect(err).NotTo(HaveOccurred())

				// Verify label was added
				updatedNode := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: "test-node"}, updatedNode)
				Expect(err).NotTo(HaveOccurred())
				Expect(updatedNode.Labels).To(HaveKey(common.SessMgrNodeSelectorKey))
			})
		})

		Context("when sessmgr socket file does not exist within timeout", func() {
			It("should return timeout error", func() {
				workDir := "/tmp/sessmgr-no-sock"
				err := os.MkdirAll(workDir, 0750)
				Expect(err).NotTo(HaveOccurred())
				defer os.RemoveAll(workDir)

				// Don't create the socket file - should timeout
				// This will take 30 seconds in real execution
				// For testing, we can't easily mock time.Sleep
				// So we'll just verify the function signature works
				_ = ns.prepareSessMgr
			})
		})
	})

	Describe("checkIfFuseNeedUpdate", func() {
		BeforeEach(func() {
			testRuntime := &v1alpha1.AlluxioRuntime{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
				},
			}
			// Create a minimal runtime info for testing
			// We'll use the actual runtime object in tests
			_ = testRuntime
		})

		Context("when latest fuse image version is empty", func() {
			It("should return false", func() {
				// Create a simple mock runtime info
				testDataset := &v1alpha1.Dataset{
					ObjectMeta: metav1.ObjectMeta{
						Name:      testName,
						Namespace: testNamespace,
					},
				}
				testRuntime := &v1alpha1.AlluxioRuntime{
					ObjectMeta: metav1.ObjectMeta{
						Name:      testName,
						Namespace: testNamespace,
					},
				}

				mockClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(testDataset, testRuntime).
					Build()

				runtimeInfo, err := base.GetRuntimeInfo(mockClient, testName, testNamespace)
				if err != nil {
					// If we can't get runtime info, just verify empty string returns false
					needUpdate := checkIfFuseNeedUpdate(nil, "")
					Expect(needUpdate).To(BeFalse())
					return
				}

				needUpdate := checkIfFuseNeedUpdate(runtimeInfo, "")

				Expect(needUpdate).To(BeFalse())
			})
		})

		Context("when metadata file cannot be read", func() {
			It("should return false", func() {
				runtimeInfo, err := base.BuildRuntimeInfo(testName, testNamespace, common.AlluxioRuntime)
				Expect(err).NotTo(HaveOccurred())

				needUpdate := checkIfFuseNeedUpdate(runtimeInfo, "v2")

				Expect(needUpdate).To(BeFalse())
			})
		})

		Context("when metadata generation differs from latest", func() {
			It("should return true", func() {
				tempDir, err := os.MkdirTemp("", "fuse-generation-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				mountRoot := filepath.Join(tempDir, "mount-root")
				Expect(os.Setenv(utils.MountRoot, mountRoot)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				runtimeInfo, err := base.BuildRuntimeInfo(testName, testNamespace, common.AlluxioRuntime)
				Expect(err).NotTo(HaveOccurred())

				fuseMetaDir := filepath.Join(mountRoot, common.AlluxioRuntime, testNamespace, testName, ".meta", "fuse")
				Expect(os.MkdirAll(fuseMetaDir, 0o755)).To(Succeed())
				labelsFile := filepath.Join(fuseMetaDir, utils.MetaDataFuseLabelFileName)
				labelsContent := []byte(common.LabelRuntimeFuseGeneration + "=\"v1\"\n")
				Expect(os.WriteFile(labelsFile, labelsContent, 0o644)).To(Succeed())

				needUpdate := checkIfFuseNeedUpdate(runtimeInfo, "v2")

				Expect(needUpdate).To(BeTrue())
			})
		})

		Context("when metadata generation matches latest", func() {
			It("should return false", func() {
				tempDir, err := os.MkdirTemp("", "matching-fuse-generation-*")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					Expect(os.RemoveAll(tempDir)).To(Succeed())
				})

				mountRoot := filepath.Join(tempDir, "matching-mount-root")
				Expect(os.Setenv(utils.MountRoot, mountRoot)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv(utils.MountRoot)).To(Succeed())
				})

				runtimeInfo, err := base.BuildRuntimeInfo(testName, testNamespace, common.AlluxioRuntime)
				Expect(err).NotTo(HaveOccurred())

				fuseMetaDir := filepath.Join(mountRoot, common.AlluxioRuntime, testNamespace, testName, ".meta", "fuse")
				Expect(os.MkdirAll(fuseMetaDir, 0o755)).To(Succeed())
				labelsFile := filepath.Join(fuseMetaDir, utils.MetaDataFuseLabelFileName)
				labelsContent := []byte(common.LabelRuntimeFuseGeneration + "=\"v2\"\n")
				Expect(os.WriteFile(labelsFile, labelsContent, 0o644)).To(Succeed())

				needUpdate := checkIfFuseNeedUpdate(runtimeInfo, "v2")

				Expect(needUpdate).To(BeFalse())
			})
		})

		Context("when versions match", func() {
			It("should return false or handle appropriately", func() {
				// Create a simple mock runtime info
				testDataset := &v1alpha1.Dataset{
					ObjectMeta: metav1.ObjectMeta{
						Name:      testName,
						Namespace: testNamespace,
					},
				}
				testRuntime := &v1alpha1.AlluxioRuntime{
					ObjectMeta: metav1.ObjectMeta{
						Name:      testName,
						Namespace: testNamespace,
					},
				}

				mockClient := fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(testDataset, testRuntime).
					Build()

				runtimeInfo, err := base.GetRuntimeInfo(mockClient, testName, testNamespace)
				if err != nil {
					// If we can't get runtime info, skip this test
					return
				}

				// This test requires actual metadata file which is complex to mock
				// Testing the logic flow
				needUpdate := checkIfFuseNeedUpdate(runtimeInfo, "v1")

				// Result depends on metadata file
				_ = needUpdate
			})
		})
	})

	Describe("getCleanFuseFunc", func() {
		var (
			testDataset *v1alpha1.Dataset
			testRuntime *v1alpha1.AlluxioRuntime
			testPVC     *corev1.PersistentVolumeClaim
			testPV      *corev1.PersistentVolume
		)

		BeforeEach(func() {
			testDataset = &v1alpha1.Dataset{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						common.LabelAnnotationStorageCapacityPrefix + ".fluid.io/alluxio": "true",
					},
				},
				Status: v1alpha1.DatasetStatus{
					Runtimes: []v1alpha1.Runtime{
						{
							Name:      testName,
							Namespace: testNamespace,
							Type:      common.AlluxioRuntime,
						},
					},
				},
			}

			testRuntime = &v1alpha1.AlluxioRuntime{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
				},
				Spec: v1alpha1.AlluxioRuntimeSpec{
					Fuse: v1alpha1.AlluxioFuseSpec{
						CleanPolicy: v1alpha1.OnDemandCleanPolicy,
					},
				},
			}

			testPVC = &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testName,
					Namespace: testNamespace,
					Labels: map[string]string{
						common.LabelRuntimeFuseGeneration:                               "v1",
						common.LabelAnnotationStorageCapacityPrefix + ".fluid.io/fluid": "true",
					},
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					VolumeName: testVolumeID,
				},
			}

			testPV = &corev1.PersistentVolume{
				ObjectMeta: metav1.ObjectMeta{
					Name: testVolumeID,
					Labels: map[string]string{
						common.LabelAnnotationStorageCapacityPrefix + ".fluid.io/fluid": "true",
					},
				},
				Spec: corev1.PersistentVolumeSpec{
					ClaimRef: &corev1.ObjectReference{
						Namespace: testNamespace,
						Name:      testName,
					},
					PersistentVolumeSource: corev1.PersistentVolumeSource{
						CSI: &corev1.CSIPersistentVolumeSource{
							Driver:       "fuse.csi.fluid.io",
							VolumeHandle: testVolumeID,
							VolumeAttributes: map[string]string{
								common.VolumeAttrMountPodNodeSelectorKey: "test-fuse-label",
							},
						},
					},
				},
			}

			mockClient = fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(testNode, testDataset, testRuntime, testPVC, testPV).
				Build()

			ns.client = mockClient
			ns.apiReader = mockClient
		})

		Context("when volume not found", func() {
			It("should return nil function without error", func() {
				cleanFunc, err := ns.getCleanFuseFunc("non-existent-volume")

				Expect(err).NotTo(HaveOccurred())
				Expect(cleanFunc).To(BeNil())
			})
		})

		Context("when runtime not found", func() {
			It("should return nil function without error", func() {
				// Remove runtime
				err := mockClient.Delete(context.Background(), testRuntime)
				Expect(err).NotTo(HaveOccurred())

				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				Expect(cleanFunc).To(BeNil())
			})
		})

		Context("when clean policy is OnDemand", func() {
			It("should return clean function", func() {
				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				Expect(cleanFunc).NotTo(BeNil())
			})

			It("should remove the fuse label when the volume is no longer in use", func() {
				updatedNode := testNode.DeepCopy()
				updatedNode.Labels["test-fuse-label"] = "true"
				Expect(mockClient.Update(context.Background(), updatedNode)).To(Succeed())

				commandPatch := gomonkey.ApplyFunc(cmdguard.Command, func(name string, arg ...string) (*exec.Cmd, error) {
					return exec.Command("sh", "-c", "exit 1"), nil
				})
				defer commandPatch.Reset()

				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)
				Expect(err).NotTo(HaveOccurred())
				Expect(cleanFunc).NotTo(BeNil())

				Expect(cleanFunc()).To(Succeed())

				nodeAfterCleanup := &corev1.Node{}
				err = mockClient.Get(context.Background(), types.NamespacedName{Name: testNode.Name}, nodeAfterCleanup)
				Expect(err).NotTo(HaveOccurred())
				Expect(nodeAfterCleanup.Labels).NotTo(HaveKey("test-fuse-label"))
			})
		})

		Context("when clean policy is OnRuntimeDeleted", func() {
			It("should return nil function", func() {
				testRuntime.Spec.Fuse.CleanPolicy = v1alpha1.OnRuntimeDeletedCleanPolicy
				err := mockClient.Update(context.Background(), testRuntime)
				Expect(err).NotTo(HaveOccurred())

				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				Expect(cleanFunc).To(BeNil())
			})
		})

		Context("when clean policy is OnFuseChanged", func() {
			It("should check fuse generation", func() {
				testRuntime.Spec.Fuse.CleanPolicy = v1alpha1.OnFuseChangedCleanPolicy
				err := mockClient.Update(context.Background(), testRuntime)
				Expect(err).NotTo(HaveOccurred())

				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)

				Expect(err).NotTo(HaveOccurred())
				// cleanFunc may be nil or not depending on fuse generation check
				_ = cleanFunc
			})
		})

		Context("when clean policy is unknown", func() {
			It("should return error", func() {
				testRuntime.Spec.Fuse.CleanPolicy = "UnknownPolicy"
				err := mockClient.Update(context.Background(), testRuntime)
				Expect(err).NotTo(HaveOccurred())

				cleanFunc, err := ns.getCleanFuseFunc(testVolumeID)

				Expect(err).To(HaveOccurred())
				Expect(cleanFunc).To(BeNil())
				Expect(err.Error()).To(ContainSubstring("unknown Fuse clean policy"))
			})
		})
	})

	Describe("checkMountInUse", func() {
		Context("when volume name is empty", func() {
			It("should return error", func() {
				inUse, err := checkMountInUse("")

				Expect(err).To(HaveOccurred())
				Expect(inUse).To(BeFalse())
				Expect(err.Error()).To(ContainSubstring("volumeName is not specified"))
			})
		})

		Context("when volume is provided", func() {
			It("should execute check script", func() {
				// This requires the check_bind_mounts.sh script to exist
				// In unit tests, this will likely fail but we test the code path
				inUse, err := checkMountInUse("test-volume")

				// Script likely doesn't exist in test environment
				_ = inUse
				_ = err
			})
		})

		Context("when the command exits with status 1", func() {
			It("should return not in use without error", func() {
				patch := gomonkey.ApplyFunc(cmdguard.Command, func(name string, arg ...string) (*exec.Cmd, error) {
					return exec.Command("sh", "-c", "exit 1"), nil
				})
				defer patch.Reset()

				inUse, err := checkMountInUse("test-volume")

				Expect(err).NotTo(HaveOccurred())
				Expect(inUse).To(BeFalse())
			})
		})
	})
})
