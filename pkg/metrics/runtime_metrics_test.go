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

package metrics

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestGetOrCreateRuntimeMetrics(t *testing.T) {
	first := GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "cached")
	second := GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "cached")
	other := GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "other")

	t.Cleanup(first.Forget)
	t.Cleanup(other.Forget)

	if first != second {
		t.Errorf("GetOrCreateRuntimeMetrics returned different instances for the same key")
	}
	if first == other {
		t.Errorf("GetOrCreateRuntimeMetrics returned the same instance for different keys")
	}
	if first.runtimeType != "AlluxioRuntime" {
		t.Errorf("runtimeType = %q, want %q", first.runtimeType, "AlluxioRuntime")
	}
	if first.runtimeKey != "test-runtime/cached" {
		t.Errorf("runtimeKey = %q, want %q", first.runtimeKey, "test-runtime/cached")
	}
	if got := first.labels["runtime"]; got != "test-runtime/cached" {
		t.Errorf("runtime label = %q, want %q", got, "test-runtime/cached")
	}
	if got := first.labels["runtime_type"]; got != "alluxioruntime" {
		t.Errorf("runtime_type label = %q, want %q", got, "alluxioruntime")
	}
}

func TestRuntimeMetricsCountersAndForget(t *testing.T) {
	metric := GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "counters")
	t.Cleanup(metric.Forget)

	registry := prometheus.NewRegistry()
	registry.MustRegister(runtimeSetupErrorTotal, runtimeHealthCheckErrorTotal)

	metric.SetupErrorInc()
	metric.SetupErrorInc()
	metric.HealthCheckErrorInc()

	if got, found := gatherValue(t, registry, "runtime_setup_error_total", metric.labels); !found || got != 2 {
		t.Errorf("runtime_setup_error_total = %v (found=%v), want 2", got, found)
	}
	if got, found := gatherValue(t, registry, "runtime_sync_healthcheck_error_total", metric.labels); !found || got != 1 {
		t.Errorf("runtime_sync_healthcheck_error_total = %v (found=%v), want 1", got, found)
	}

	metric.Forget()

	if _, found := gatherValue(t, registry, "runtime_setup_error_total", metric.labels); found {
		t.Errorf("runtime_setup_error_total still exists after Forget")
	}
	if _, found := gatherValue(t, registry, "runtime_sync_healthcheck_error_total", metric.labels); found {
		t.Errorf("runtime_sync_healthcheck_error_total still exists after Forget")
	}
	if _, found := runtimeMetricsMap.Load(metric.runtimeKey); found {
		t.Errorf("runtime metrics entry %q still exists after Forget", metric.runtimeKey)
	}

	// A forgotten metric must be recreated on the next request.
	recreated := GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "counters")
	t.Cleanup(recreated.Forget)
	if recreated == metric {
		t.Errorf("GetOrCreateRuntimeMetrics returned the forgotten instance")
	}
}

func TestGetOrCreateRuntimeMetricsConcurrent(t *testing.T) {
	const goroutines = 64

	var (
		wg      sync.WaitGroup
		results = make(chan *runtimeMetrics, goroutines)
	)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- GetOrCreateRuntimeMetrics("AlluxioRuntime", "test-runtime", "concurrent")
		}()
	}
	wg.Wait()
	close(results)

	var first *runtimeMetrics
	for metric := range results {
		if first == nil {
			first = metric
			continue
		}
		if metric != first {
			t.Fatalf("concurrent GetOrCreateRuntimeMetrics returned multiple instances")
		}
	}
	t.Cleanup(first.Forget)
}
