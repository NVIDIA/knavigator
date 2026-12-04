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
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// DeleteAllObjects must not read the object map while SetObjInfo writes it.
// Run with -race: the unguarded read is reported as a data race.
func TestDeleteAllObjectsWithConcurrentSetObjInfo(t *testing.T) {
	t.Parallel()

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	require.NoError(t, eng.SetObjInfo("seed", &ObjInfo{Names: []string{"a"}}))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			eng.DeleteAllObjects(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = eng.SetObjInfo(fmt.Sprintf("id-%d", i), &ObjInfo{Names: []string{"b"}})
		}
	}()
	wg.Wait()
}
