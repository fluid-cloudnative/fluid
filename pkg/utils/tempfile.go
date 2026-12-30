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

package utils

import (
	"io"
	"os"
)

// WriteTempFile creates a new file in the default temporary directory, writes
// data to it through the opened handle and closes it. The file name is
// generated from pattern as described by os.CreateTemp. If any step fails, the
// file is removed and an empty name is returned along with the error.
func WriteTempFile(pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}

	return writeAndClose(f, f.Name(), data)
}

// writeAndClose writes data to w and closes it. If either step fails, it
// removes the file at name and returns an empty name with the first error.
func writeAndClose(w io.WriteCloser, name string, data []byte) (string, error) {
	_, err := w.Write(data)
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}

	return name, nil
}
