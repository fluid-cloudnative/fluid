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
	"k8s.io/apimachinery/pkg/types"
	utilcache "k8s.io/apimachinery/pkg/util/cache"
)

func setupFuseTemplateCache(t *testing.T, ttl time.Duration) *fakeClock {
	t.Helper()

	oldCache, oldTTL := fuseTemplateCache, timeToLive
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	fuseTemplateCache = utilcache.NewLRUExpireCacheWithClock(8, clock)
	timeToLive = ttl

	t.Cleanup(func() {
		fuseTemplateCache, timeToLive = oldCache, oldTTL
	})

	return clock
}

func TestToFuseTemplateKey(t *testing.T) {
	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	option := common.FuseSidecarInjectOption{
		EnableCacheDir:             true,
		SkipSidecarPostStartInject: false,
	}

	want := "default/demo/EnableCacheDir=true;SkipSidecarPostStartInject=false"
	if got := toFuseTemplateKey(key, option); got != want {
		t.Errorf("toFuseTemplateKey() = %q, want %q", got, want)
	}
}

func TestGetFuseTemplateByKeyWhenCacheDisabled(t *testing.T) {
	oldCache := fuseTemplateCache
	fuseTemplateCache = nil
	t.Cleanup(func() {
		fuseTemplateCache = oldCache
	})

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	option := common.FuseSidecarInjectOption{EnableCacheDir: true}

	if info, found := GetFuseTemplateByKey(key, option); found || info != nil {
		t.Errorf("GetFuseTemplateByKey() = (%v, %v), want (nil, false) when cache is disabled", info, found)
	}

	// Adding to a disabled cache must be a no-op instead of panicking.
	AddFuseTemplateByKey(key, option, &common.FuseInjectionTemplate{})

	if info, found := GetFuseTemplateByKey(key, option); found || info != nil {
		t.Errorf("GetFuseTemplateByKey() = (%v, %v), want (nil, false) after adding to a disabled cache", info, found)
	}
}

func TestAddAndGetFuseTemplateByKey(t *testing.T) {
	setupFuseTemplateCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	option := common.FuseSidecarInjectOption{EnableCacheDir: true}
	template := &common.FuseInjectionTemplate{}

	AddFuseTemplateByKey(key, option, template)

	got, found := GetFuseTemplateByKey(key, option)
	if !found {
		t.Fatalf("GetFuseTemplateByKey() did not find the entry added by AddFuseTemplateByKey()")
	}
	if got != template {
		t.Errorf("GetFuseTemplateByKey() did not return the stored template")
	}
}

func TestFuseTemplateKeyIncludesInjectOption(t *testing.T) {
	setupFuseTemplateCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	optionWithCacheDir := common.FuseSidecarInjectOption{EnableCacheDir: true}
	optionWithoutCacheDir := common.FuseSidecarInjectOption{EnableCacheDir: false}
	template := &common.FuseInjectionTemplate{}

	AddFuseTemplateByKey(key, optionWithCacheDir, template)

	if _, found := GetFuseTemplateByKey(key, optionWithoutCacheDir); found {
		t.Errorf("GetFuseTemplateByKey() found an entry stored under a different inject option")
	}
}

func TestAddFuseTemplateByKeyDoesNotOverwrite(t *testing.T) {
	setupFuseTemplateCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	option := common.FuseSidecarInjectOption{EnableCacheDir: true}
	first := &common.FuseInjectionTemplate{}
	second := &common.FuseInjectionTemplate{}

	AddFuseTemplateByKey(key, option, first)
	AddFuseTemplateByKey(key, option, second)

	got, found := GetFuseTemplateByKey(key, option)
	if !found {
		t.Fatalf("GetFuseTemplateByKey() did not find the cached entry")
	}
	if got != first {
		t.Errorf("cached fuse template was overwritten by a second AddFuseTemplateByKey call")
	}
}

func TestGetFuseTemplateByKeyMissing(t *testing.T) {
	setupFuseTemplateCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "missing"}
	option := common.FuseSidecarInjectOption{EnableCacheDir: true}

	if info, found := GetFuseTemplateByKey(key, option); found || info != nil {
		t.Errorf("GetFuseTemplateByKey() = (%v, %v), want (nil, false) for an unknown key", info, found)
	}
}

func TestFuseTemplateCacheEntryExpires(t *testing.T) {
	clock := setupFuseTemplateCache(t, time.Minute)

	key := types.NamespacedName{Namespace: "default", Name: "demo"}
	option := common.FuseSidecarInjectOption{EnableCacheDir: true}
	template := &common.FuseInjectionTemplate{}

	AddFuseTemplateByKey(key, option, template)
	if _, found := GetFuseTemplateByKey(key, option); !found {
		t.Fatalf("GetFuseTemplateByKey() did not find the entry before its TTL elapsed")
	}

	clock.Advance(2 * time.Minute)

	if info, found := GetFuseTemplateByKey(key, option); found || info != nil {
		t.Errorf("GetFuseTemplateByKey() = (%v, %v), want (nil, false) after the TTL elapsed", info, found)
	}
}
