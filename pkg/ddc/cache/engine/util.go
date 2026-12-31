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

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/utils"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Precomputed max lengths for the 63-char DNS limit
const (
	secretVolumeNamePrefix   = "cache-mnt-secret-"
	secretMaxTotalLength     = validation.DNS1035LabelMaxLength
	prefixSecretVolumeLength = len(secretVolumeNamePrefix)
	hashSuffixLength         = 8
	truncatedSecretMaxLength = secretMaxTotalLength - prefixSecretVolumeLength - hashSuffixLength

	// dottedSecretVolumeNamePrefix is used when the legacy name would contain dots.
	// It is not a prefix of secretVolumeNamePrefix (nor the reverse), so the
	// sanitized names can never collide with the legacy names.
	dottedSecretVolumeNamePrefix = "cache-mnt-sec-"
)

// GetComponentServiceName gets the component service name.
func GetComponentServiceName(runtimeName string, componentType common.ComponentType) string {
	return fmt.Sprintf("svc-%s-%s", runtimeName, componentType)
}

// getFuseMountPointVolumeName get the volume name of mount path in fuse pod.
func (e *CacheEngine) getFuseMountPointVolumeName() string {
	return "fluid-cache-runtime-shared-path"
}

func (e *CacheEngine) getFuseMountPoint() string {
	mountRoot, err := utils.GetMountRoot()
	if err != nil {
		mountRoot = "/" + common.CacheRuntime
	} else {
		mountRoot = mountRoot + "/" + common.CacheRuntime
	}

	e.Log.Info("mountRoot", "path", mountRoot)
	return fmt.Sprintf("%s/%s/%s/cache-fuse", mountRoot, e.namespace, e.name)
}

func (e *CacheEngine) getRuntimeConfigVolumeName() (targetPath string) {
	return fmt.Sprintf("fluid-runtime-%s-config", e.name)
}

// getRuntimeConfigDir defines the mount directory of runtime config in the pod.
func (e *CacheEngine) getRuntimeConfigDir() string {
	return "/etc/fluid/config"
}

// getRuntimeConfigPath defines the mount path of runtime config in the pod.
func (e *CacheEngine) getRuntimeConfigPath() string {
	return fmt.Sprintf("%s/%s", e.getRuntimeConfigDir(), e.getRuntimeConfigFileName())
}
func (e *CacheEngine) getRuntimeConfigFileName() string {
	return "runtime.json"
}

// getRuntimeShFileName defines the file name of the shell-format runtime config, used by
// FUSE-less clients that source it instead of parsing runtime.json.
func (e *CacheEngine) getRuntimeShFileName() string {
	return "runtime.sh"
}

func (e *CacheEngine) getRuntimeClassExtraConfigMapVolumeName(name string) string {
	return fmt.Sprintf("fluid-extra-%s-%s", e.name, name)
}

// getSecretVolumeName generates the volume name for a secret mount
func getSecretVolumeName(name string) string {
	volumeName := legacySecretVolumeName(name)
	// A secret name is a DNS-1123 subdomain and may contain dots, but a volume
	// name must be a DNS-1123 label. Keep every name that is already valid
	// (including long names whose dots were truncated away) and only rename
	// the invalid ones: replace the dots and hash the original name.
	if strings.Contains(volumeName, ".") {
		return hashedSecretVolumeName(dottedSecretVolumeNamePrefix, strings.ReplaceAll(name, ".", "-"), name)
	}
	return volumeName
}

// legacySecretVolumeName is the original naming scheme, kept unchanged so that
// existing volume names stay stable.
func legacySecretVolumeName(name string) string {
	fullName := fmt.Sprintf("%s%s", secretVolumeNamePrefix, name)
	// check volume name length
	if len(fullName) <= validation.DNS1035LabelMaxLength {
		return fullName
	}

	// Case 2: Long name - truncate + hash (fallback)
	return hashedSecretVolumeName(secretVolumeNamePrefix, name, name)
}

// hashedSecretVolumeName returns prefix + base truncated to fit the 63-char limit
// + an 8-char SHA-256 hash of the ORIGINAL secret name (prevents collisions).
func hashedSecretVolumeName(prefix, base, original string) string {
	maxBaseLength := secretMaxTotalLength - len(prefix) - hashSuffixLength
	if len(base) > maxBaseLength {
		base = base[:maxBaseLength]
	}

	hash := sha256.Sum256([]byte(original))
	shortHash := hex.EncodeToString(hash[:])[:hashSuffixLength]

	return prefix + base + shortHash
}

// getSecretMountPath generates the base mount path for a secret in the container
func getSecretMountPath(secretName string) string {
	return fmt.Sprintf("/etc/fluid/secrets/%s", secretName)
}

// getSecretFilePath generates the full file path for a secret key in the container
func getSecretFilePath(secretName, secretKey string) string {
	return fmt.Sprintf("%s/%s", getSecretMountPath(secretName), secretKey)
}

func GetMemoryTieredStoreMountPath(_ int) string {
	return "/dev/shm"
}

func GetHostPathTieredStoreMountPath(levelIndex int, pathIndex int) string {
	return getTieredStoreMountPath(levelIndex, pathIndex, "hostpath")
}

func GetEmptyDirTieredStoreMountPath(levelIndex int) string {
	return getTieredStoreMountPath(levelIndex, 0, "emptydir")
}

// getTieredStoreMountPath generates the mount path for a tiered store medium
func getTieredStoreMountPath(levelIndex int, pathIndex int, mediumType string) string {
	return fmt.Sprintf("/etc/fluid/mount/tiered-store/level-%d-index-%d-%s", levelIndex, pathIndex, mediumType)
}

// getTieredStoreVolumeName generates the volume name for an indexed tiered store medium
func getTieredStoreVolumeName(levelIndex int, pathIndex int) string {
	return fmt.Sprintf("%s%d-index-%d", tieredStoreVolumeNamePrefix, levelIndex, pathIndex)
}

// getMemoryTieredStoreVolumeName generates the volume name for the process memory medium
func getMemoryTieredStoreVolumeName(levelIndex int) string {
	return fmt.Sprintf("%s%d-memory", tieredStoreVolumeNamePrefix, levelIndex)
}
