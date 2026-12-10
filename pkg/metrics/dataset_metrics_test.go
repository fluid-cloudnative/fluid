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

func TestGetOrCreateDatasetMetrics(t *testing.T) {
	first := GetOrCreateDatasetMetrics("test-dataset", "cached")
	second := GetOrCreateDatasetMetrics("test-dataset", "cached")
	other := GetOrCreateDatasetMetrics("test-dataset", "other")

	t.Cleanup(first.Forget)
	t.Cleanup(other.Forget)

	if first != second {
		t.Errorf("GetOrCreateDatasetMetrics returned different instances for the same key")
	}
	if first == other {
		t.Errorf("GetOrCreateDatasetMetrics returned the same instance for different keys")
	}
	if first.datasetKey != "test-dataset/cached" {
		t.Errorf("datasetKey = %q, want %q", first.datasetKey, "test-dataset/cached")
	}
	if got := first.labels["dataset"]; got != "test-dataset/cached" {
		t.Errorf("dataset label = %q, want %q", got, "test-dataset/cached")
	}
}

func TestDatasetMetricsSetAndForget(t *testing.T) {
	metric := GetOrCreateDatasetMetrics("test-dataset", "set-and-forget")
	t.Cleanup(metric.Forget)

	registry := prometheus.NewRegistry()
	registry.MustRegister(datasetUFSFileNum, datasetUFSTotalSize)

	metric.SetUFSTotalSize(2048)
	metric.SetUFSFileNum(16)

	if got, found := gatherValue(t, registry, "dataset_ufs_total_size", metric.labels); !found || got != 2048 {
		t.Errorf("dataset_ufs_total_size = %v (found=%v), want 2048", got, found)
	}
	if got, found := gatherValue(t, registry, "dataset_ufs_file_num", metric.labels); !found || got != 16 {
		t.Errorf("dataset_ufs_file_num = %v (found=%v), want 16", got, found)
	}

	// Setting a gauge again must overwrite the previous value.
	metric.SetUFSTotalSize(4096)
	if got, _ := gatherValue(t, registry, "dataset_ufs_total_size", metric.labels); got != 4096 {
		t.Errorf("dataset_ufs_total_size = %v, want 4096 after overwrite", got)
	}

	metric.Forget()

	if _, found := gatherValue(t, registry, "dataset_ufs_total_size", metric.labels); found {
		t.Errorf("dataset_ufs_total_size still exists after Forget")
	}
	if _, found := gatherValue(t, registry, "dataset_ufs_file_num", metric.labels); found {
		t.Errorf("dataset_ufs_file_num still exists after Forget")
	}
	if _, found := datasetMetricsMap.Load(metric.datasetKey); found {
		t.Errorf("dataset metrics entry %q still exists after Forget", metric.datasetKey)
	}

	// A forgotten metric must be recreated on the next request.
	recreated := GetOrCreateDatasetMetrics("test-dataset", "set-and-forget")
	t.Cleanup(recreated.Forget)
	if recreated == metric {
		t.Errorf("GetOrCreateDatasetMetrics returned the forgotten instance")
	}
}

func TestGetOrCreateDatasetMetricsConcurrent(t *testing.T) {
	const goroutines = 64

	var (
		wg      sync.WaitGroup
		results = make(chan *datasetMetrics, goroutines)
	)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- GetOrCreateDatasetMetrics("test-dataset", "concurrent")
		}()
	}
	wg.Wait()
	close(results)

	var first *datasetMetrics
	for metric := range results {
		if first == nil {
			first = metric
			continue
		}
		if metric != first {
			t.Fatalf("concurrent GetOrCreateDatasetMetrics returned multiple instances")
		}
	}
	t.Cleanup(first.Forget)
}
