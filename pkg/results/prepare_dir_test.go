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

func TestPrepareDir(t *testing.T) {
	t.Run("creates the directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "b")
		require.NoError(t, prepareDir(dir))
		info, err := os.Stat(dir)
		require.NoError(t, err)
		require.True(t, info.IsDir())
	})

	t.Run("removes a stale manifest and keeps other files", func(t *testing.T) {
		dir := t.TempDir()
		manifest := filepath.Join(dir, "manifest.json")
		other := filepath.Join(dir, "results.json")
		require.NoError(t, os.WriteFile(manifest, []byte("{}"), 0o600))
		require.NoError(t, os.WriteFile(other, []byte("{}"), 0o600))

		require.NoError(t, prepareDir(dir))
		require.NoFileExists(t, manifest)
		require.FileExists(t, other)
	})

	t.Run("fails when the path is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		require.Error(t, prepareDir(file))
	})
}
