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

import "testing"

func TestLabelKeyFunc(t *testing.T) {
	testCases := []struct {
		name      string
		namespace string
		object    string
		want      string
	}{
		{
			name:      "namespace and name",
			namespace: "default",
			object:    "demo",
			want:      "default/demo",
		},
		{
			name:      "empty object name",
			namespace: "default",
			object:    "",
			want:      "default/",
		},
		{
			name:      "empty namespace",
			namespace: "",
			object:    "demo",
			want:      "/demo",
		},
		{
			name:      "both empty",
			namespace: "",
			object:    "",
			want:      "/",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := labelKeyFunc(testCase.namespace, testCase.object); got != testCase.want {
				t.Errorf("labelKeyFunc(%q, %q) = %q, want %q", testCase.namespace, testCase.object, got, testCase.want)
			}
		})
	}
}
