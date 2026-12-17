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
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// gatherValue returns the value of the metric with the given name and label
// set from the provided registry. The boolean result reports whether a
// matching series exists.
func gatherValue(t *testing.T, registry *prometheus.Registry, name string, labels prometheus.Labels) (float64, bool) {
	t.Helper()

	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("failed to gather metrics: %v", err)
	}

	for _, metricFamily := range metricFamilies {
		if metricFamily.GetName() != name {
			continue
		}
		for _, metric := range metricFamily.GetMetric() {
			if !hasLabels(metric.GetLabel(), labels) {
				continue
			}
			switch metricFamily.GetType() {
			case dto.MetricType_GAUGE:
				return metric.GetGauge().GetValue(), true
			case dto.MetricType_COUNTER:
				return metric.GetCounter().GetValue(), true
			default:
				t.Fatalf("metric %q has unsupported type %v", name, metricFamily.GetType())
			}
		}
	}

	return 0, false
}

// hasLabels reports whether the metric's label pairs contain exactly the
// expected labels and values.
func hasLabels(actual []*dto.LabelPair, expected prometheus.Labels) bool {
	if len(actual) != len(expected) {
		return false
	}
	for _, pair := range actual {
		want, ok := expected[pair.GetName()]
		if !ok || want != pair.GetValue() {
			return false
		}
	}
	return true
}
