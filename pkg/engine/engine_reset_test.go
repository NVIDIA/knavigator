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

package engine

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A second run on the same engine, as the server does, reuses task IDs of the first.
func TestResetClearsRegistry(t *testing.T) {
	for name, cleanup := range map[string]*CleanupInfo{
		"cleanup off": nil,
		"cleanup on":  {Enabled: true, Timeout: time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			eng, err := New(nil, cleanup, true)
			require.NoError(t, err)
			require.NoError(t, eng.SetObjType("register", &RegisterObjParams{}))
			require.NoError(t, eng.SetObjInfo("submit", &ObjInfo{}))

			require.NoError(t, eng.Reset(context.Background()))

			require.NoError(t, eng.SetObjType("register", &RegisterObjParams{}))
			require.NoError(t, eng.SetObjInfo("submit", &ObjInfo{}))
		})
	}
}
