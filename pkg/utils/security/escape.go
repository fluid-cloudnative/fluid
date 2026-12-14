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
	"strings"
)

// EscapeBashStr leaves strings containing only [A-Za-z0-9._/:=@,+-] unchanged.
// All other strings use Bash ANSI-C quoting to preserve shell argument boundaries.
// Control and non-ASCII bytes are encoded to keep the result printable and on one line.
// See https://www.gnu.org/software/bash/manual/html_node/ANSI_002dC-Quoting.html.
//
// abc -> abc
// a b -> $'a b'
// $a -> $'$a'
func EscapeBashStr(s string) string {
	if isSafeBashString(s) {
		return s
	}

	var result strings.Builder
	result.Grow(len(s) + 3)
	result.WriteString("$'")

	for i := 0; i < len(s); i++ {
		b := s[i]
		switch b {
		case '\\':
			result.WriteString(`\\`)
		case '\'':
			result.WriteString(`\'`)
		case '\n':
			result.WriteString(`\n`)
		case '\r':
			result.WriteString(`\r`)
		case '\t':
			result.WriteString(`\t`)
		default:
			if b >= 0x20 && b <= 0x7e {
				result.WriteByte(b)
				continue
			}

			const hexDigits = "0123456789abcdef"
			result.WriteString(`\x`)
			result.WriteByte(hexDigits[b>>4])
			result.WriteByte(hexDigits[b&0x0f])
		}
	}

	result.WriteByte('\'')
	return result.String()
}

func isSafeBashString(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
			continue
		}

		switch b {
		case '.', '_', '/', ':', '=', '@', ',', '+', '-':
			continue
		default:
			return false
		}
	}
	return true
}
