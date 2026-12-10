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

package security

import (
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("EscapeBashStr", func() {
	DescribeTable("returns allowlisted strings unchanged",
		func(input string) {
			Expect(EscapeBashStr(input)).To(Equal(input))
		},
		Entry("empty string", ""),
		Entry("alphanumeric", "abcXYZ012"),
		Entry("volume name", "test-volume"),
		Entry("HTTP URL", "http://minio.kube-system:9000/minio/dynamic-ce"),
		Entry("Redis URL", "redis://redis.team-a.svc.cluster.local:6379/1"),
		Entry("key-value pair", "key=value"),
		Entry("email address", "user@example.com"),
		Entry("comma-separated values", "first,second"),
		Entry("plus sign", "a+b"),
	)

	DescribeTable("uses ANSI-C quoting for strings outside the allowlist",
		func(input, expected string) {
			Expect(EscapeBashStr(input)).To(Equal(expected))
		},
		Entry("spaces", "two words", `$'two words'`),
		Entry("newline", "line1\nline2", `$'line1\nline2'`),
		Entry("carriage return", "line1\rline2", `$'line1\rline2'`),
		Entry("tab", "column1\tcolumn2", `$'column1\tcolumn2'`),
		Entry("single quote", "single'quote", `$'single\'quote'`),
		Entry("double quote", `say "hello"`, `$'say "hello"'`),
		Entry("backslash", `path\name`, `$'path\\name'`),
		Entry("variable expansion", "$HOME", `$'$HOME'`),
		Entry("command substitution", "$(command)", `$'$(command)'`),
		Entry("backticks", "`command`", "$'`command`'"),
		Entry("command separator", "first;second", `$'first;second'`),
		Entry("background operator", "first&second", `$'first&second'`),
		Entry("pipeline", "first|second", `$'first|second'`),
		Entry("input redirection", "input<file", `$'input<file'`),
		Entry("output redirection", "output>file", `$'output>file'`),
		Entry("braces", "{first,second}", `$'{first,second}'`),
		Entry("glob", "*.tmp", `$'*.tmp'`),
		Entry("character class", "[abc]", `$'[abc]'`),
		Entry("home expansion", "~/file", `$'~/file'`),
		Entry("comment", "#comment", `$'#comment'`),
	)

	It("encodes every control byte without emitting it literally", func() {
		for b := 0; b <= 0x1f; b++ {
			input := "before" + string([]byte{byte(b)}) + "after"
			encoded := EscapeBashStr(input)
			Expect(encoded).To(HavePrefix("$'before"), "byte %#x", b)
			Expect(encoded).To(HaveSuffix("after'"), "byte %#x", b)
			Expect(strings.Contains(encoded, string([]byte{byte(b)}))).To(BeFalse(), "byte %#x", b)
			Expect(isPrintableASCII(encoded)).To(BeTrue(), "byte %#x: %q", b, encoded)
		}

		encoded := EscapeBashStr("before\x7fafter")
		Expect(encoded).To(Equal(`$'before\x7fafter'`))
	})

	It("encodes non-ASCII bytes as hexadecimal escapes", func() {
		Expect(EscapeBashStr("世界")).To(Equal(`$'\xe4\xb8\x96\xe7\x95\x8c'`))
		Expect(EscapeBashStr(string([]byte{0x80, 0xff}))).To(Equal(`$'\x80\xff'`))
	})

	It("round-trips representative values through Bash as single arguments", func() {
		if _, err := exec.LookPath("bash"); err != nil {
			Skip("Bash is not available")
		}

		// Unix arguments cannot contain NUL, so cover every other byte in one value.
		allNonNullBytes := make([]byte, 0, 255)
		for b := 1; b <= 255; b++ {
			allNonNullBytes = append(allNonNullBytes, byte(b))
		}

		inputs := []string{
			"plain",
			"two words",
			"line1\nline2",
			"single'quote",
			`path\name`,
			`$HOME;printf unexpected`,
			`*.tmp`,
			"control:\x01\x1f\x7f",
			"世界",
			string(allNonNullBytes),
		}
		for _, input := range inputs {
			command := exec.Command("bash", "-c", `printf '%s\0' `+EscapeBashStr(input))
			output, err := command.CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), "input %q: %s", input, output)
			Expect(string(output)).To(Equal(input+"\x00"), "input %q", input)
		}
	})
})

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
