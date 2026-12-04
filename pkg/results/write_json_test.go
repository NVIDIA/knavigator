/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package results

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteJSON(t *testing.T) {
	t.Run("writes indented JSON with a trailing newline, creating the directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "out", "results.json")
		require.NoError(t, writeJSON(path, map[string]int{"a": 1}))

		data, err := os.ReadFile(path) // #nosec G304 -- a file the test wrote under t.TempDir()
		require.NoError(t, err)
		require.Equal(t, "{\n  \"a\": 1\n}\n", string(data))
	})

	t.Run("leaves no file when the value cannot be encoded", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "results.json")
		require.Error(t, writeJSON(path, make(chan int)))
		require.NoFileExists(t, path)
	})

	t.Run("fails when the parent path is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		require.Error(t, writeJSON(filepath.Join(file, "results.json"), 1))
	})
}
