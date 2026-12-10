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

package cache

import (
	"testing"
	"time"

	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/ddc/base"
	"k8s.io/apimachinery/pkg/types"
	utilcache "k8s.io/apimachinery/pkg/util/cache"
)

type fakeClock struct {
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func setupRuntimeInfoCache(t *testing.T, ttl time.Duration) *fakeClock {
	t.Helper()

	oldCache, oldTTL := runtimeInfoCache, timeToLive
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	runtimeInfoCache = utilcache.NewLRUExpireCacheWithClock(8, clock)
	timeToLive = ttl

	t.Cleanup(func() {
		runtimeInfoCache, timeToLive = oldCache, oldTTL
	})

	return clock
}

func TestGetRuntimeInfoByKeyWhenCacheDisabled(t *testing.T) {
	oldCache := runtimeInfoCache
	runtimeInfoCache = nil
	t.Cleanup(func() {
		runtimeInfoCache = oldCache
	})

	key := types.NamespacedName{Namespace: "default", Name: "demo"}

	if info, found := GetRuntimeInfoByKey(key); found || info != nil {
		t.Errorf("GetRuntimeInfoByKey() = (%v, %v), want (nil, false) when cache is disabled", info, found)
	}

	// Adding to a disabled cache must be a no-op instead of panicking.
	runtimeInfo, err := base.BuildRuntimeInfo("demo", "default", common.AlluxioRuntime)
	if err != nil {
		t.Fatalf("failed to build runtime info: %v", err)
	}
	AddRuntimeInfoByKey(key, runtimeInfo, true)

	if info, found := GetRuntimeInfoByKey(key); found || info != nil {
		t.Errorf("GetRuntimeInfoByKey() = (%v, %v), want (nil, false) after adding to a disabled cache", info, found)
	}
}

func TestAddAndGetRuntimeInfoByKey(t *testing.T) {
	setupRuntimeInfoCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	runtimeInfo, err := base.BuildRuntimeInfo("demo", "default", common.AlluxioRuntime)
	if err != nil {
		t.Fatalf("failed to build runtime info: %v", err)
	}

	AddRuntimeInfoByKey(key, runtimeInfo, true)

	got, found := GetRuntimeInfoByKey(key)
	if !found {
		t.Fatalf("GetRuntimeInfoByKey() did not find the entry added by AddRuntimeInfoByKey()")
	}
	if got == nil {
		t.Fatalf("GetRuntimeInfoByKey() returned a nil cache entry")
	}
	if !got.IsBelongToDataset() {
		t.Errorf("IsBelongToDataset() = false, want true")
	}
	if got.GetRuntimeInfo() != runtimeInfo {
		t.Errorf("GetRuntimeInfo() did not return the stored runtime info")
	}
}

func TestAddRuntimeInfoByKeyDoesNotOverwrite(t *testing.T) {
	setupRuntimeInfoCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	first, err := base.BuildRuntimeInfo("demo", "default", common.AlluxioRuntime)
	if err != nil {
		t.Fatalf("failed to build the first runtime info: %v", err)
	}
	second, err := base.BuildRuntimeInfo("demo", "default", common.JuiceFSRuntime)
	if err != nil {
		t.Fatalf("failed to build the second runtime info: %v", err)
	}

	AddRuntimeInfoByKey(key, first, true)
	AddRuntimeInfoByKey(key, second, false)

	got, found := GetRuntimeInfoByKey(key)
	if !found {
		t.Fatalf("GetRuntimeInfoByKey() did not find the cached entry")
	}
	if got.GetRuntimeInfo() != first {
		t.Errorf("cached runtime info was overwritten by a second AddRuntimeInfoByKey call")
	}
	if !got.IsBelongToDataset() {
		t.Errorf("IsBelongToDataset() = false, want the first cached value true")
	}
}

func TestGetRuntimeInfoByKeyMissing(t *testing.T) {
	setupRuntimeInfoCache(t, time.Minute)

	if info, found := GetRuntimeInfoByKey(types.NamespacedName{Namespace: "default", Name: "missing"}); found || info != nil {
		t.Errorf("GetRuntimeInfoByKey() = (%v, %v), want (nil, false) for an unknown key", info, found)
	}
}

func TestRuntimeInfoCacheEntryExpires(t *testing.T) {
	clock := setupRuntimeInfoCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	runtimeInfo, err := base.BuildRuntimeInfo("demo", "default", common.AlluxioRuntime)
	if err != nil {
		t.Fatalf("failed to build runtime info: %v", err)
	}

	AddRuntimeInfoByKey(key, runtimeInfo, true)
	if _, found := GetRuntimeInfoByKey(key); !found {
		t.Fatalf("GetRuntimeInfoByKey() did not find the entry before its TTL elapsed")
	}

	clock.Advance(2 * time.Minute)

	if info, found := GetRuntimeInfoByKey(key); found || info != nil {
		t.Errorf("GetRuntimeInfoByKey() = (%v, %v), want (nil, false) after the TTL elapsed", info, found)
	}
}

func TestPersistentVolumeClaimInfoCache(t *testing.T) {
	runtimeInfo, err := base.BuildRuntimeInfo("demo", "default", common.AlluxioRuntime)
	if err != nil {
		t.Fatalf("failed to build runtime info: %v", err)
	}

	cacheEntry := PersistentVolumeClaimInfoCache{
		info:      runtimeInfo,
		isDataset: true,
	}

	if got := cacheEntry.GetRuntimeInfo(); got != runtimeInfo {
		t.Errorf("GetRuntimeInfo() did not return the stored runtime info")
	}
	if !cacheEntry.IsBelongToDataset() {
		t.Errorf("IsBelongToDataset() = false, want true")
	}
}
