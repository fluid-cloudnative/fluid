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

package utils

import (
	"regexp"
	"testing"
)

func TestRandomString(t *testing.T) {
	testCases := map[string]struct {
		base    []rune
		len     int32
		wantLen int
		regex   *regexp.Regexp
	}{
		"test RandomString case 1": {
			base:    []rune("abcdefghijklmnopqrstuvwxyz"),
			len:     3,
			wantLen: 3,
			regex:   regexp.MustCompile(".*[a-z]+.*"),
		},
		"test RandomString case 2": {
			base:    []rune("0123456789"),
			len:     5,
			wantLen: 5,
			regex:   regexp.MustCompile(".*[0-9]+.*"),
		},
		"test RandomString case 3": {
			base:    []rune("abcdefghijklmnopqrstuvwxyz0123456789"),
			len:     30,
			wantLen: 30,
			regex:   regexp.MustCompile("^[0-9a-z]+$"),
		},
	}

	for k, item := range testCases {
		got := RandomString(item.base, item.len)

		if len(got) != item.wantLen || !item.regex.MatchString(got) {
			t.Errorf("%s test failure, want length:%d,got length:%d, got string:%s",
				k,
				item.wantLen,
				len(got),
				got,
			)
		}
	}
}

func TestRandomAlphaNumberString(t *testing.T) {
	testCases := map[string]struct {
		len     int32
		wantLen int
		regex   *regexp.Regexp
	}{
		"test RandomAlphaNumberString case 1": {
			len:     10,
			wantLen: 10,
			regex:   regexp.MustCompile("^[0-9a-z]+?"),
		},
		"test RandomAlphaNumberString case 2": {
			len:     20,
			wantLen: 20,
			regex:   regexp.MustCompile("^[0-9a-z]+?"),
		},
	}

	for k, item := range testCases {
		got := RandomAlphaNumberString(item.len)
		if len(got) != item.wantLen || !item.regex.MatchString(got) {
			t.Errorf("%s check failure,want length is:%d,got:%d", k, item.wantLen, len(got))
		}
	}
}

func TestRandomReplace(t *testing.T) {
	testCases := map[string]struct {
		input   string
		len     int
		wantLen int
	}{
		"test RandomReplace case 1": {
			input:   "a",
			len:     5,
			wantLen: 5,
		},
		"test RandomReplace case 2": {
			input:   "abcdef",
			len:     3,
			wantLen: len("abcdef"),
		},
	}

	for k, item := range testCases {
		got := RandomReplacePrefix(item.input, item.len)
		if len(got) != item.wantLen || item.input == got {
			t.Errorf("%s check failure,want length is:%d,got:%d", k, item.wantLen, len(got))
		}
	}
}

func TestReplacePrefix(t *testing.T) {
	testCases := map[string]struct {
		input   string
		replace string
		want    string
	}{
		"test RandomReplace case 1": {
			input:   "a",
			replace: "abc",
			want:    "abc",
		},
		"test RandomReplace case 2": {
			input:   "abcdef",
			replace: "efg",
			want:    "efg-ef",
		},
		"input as long as the prefix": {
			input:   "abc-0",
			replace: "fluid",
			want:    "fluid",
		},
		"input one byte longer than the prefix": {
			input:   "abcd-0",
			replace: "fluid",
			want:    "fluid",
		},
		"input as long as a retry prefix": {
			input:   "abcdefg-0",
			replace: "fluid-x1z",
			want:    "fluid-x1z",
		},
		"input one byte longer than a retry prefix": {
			input:   "abcdefgh-0",
			replace: "fluid-x1z",
			want:    "fluid-x1z",
		},
		"first preserved byte after the prefix": {
			input:   "abcde-0",
			replace: "fluid",
			want:    "fluid-0",
		},
		"first preserved byte after a retry prefix": {
			input:   "abcdefghi-0",
			replace: "fluid-x1z",
			want:    "fluid-x1z-0",
		},
		"volume name longer than the prefix": {
			input:   "data-vol-0",
			replace: "fluid",
			want:    "fluid-ol-0",
		},
	}

	for k, item := range testCases {
		t.Run(k, func(t *testing.T) {
			got := ReplacePrefix(item.input, item.replace)
			if item.want != got {
				t.Errorf("%s check failure,want is:%s,got:%s", k, item.want, got)
			}
		})
	}
}
