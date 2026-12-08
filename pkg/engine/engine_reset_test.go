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
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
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

// A cleanup that times out must not leave its goroutine blocked, since the server resets on every request.
func TestResetTimeoutDoesNotLeakGoroutine(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer ts.CloseClientConnections()
	client, err := dynamic.NewForConfig(&rest.Config{Host: ts.URL})
	require.NoError(t, err)

	eng, err := New(nil, &CleanupInfo{Enabled: true, Timeout: 30 * time.Millisecond}, true)
	require.NoError(t, err)
	eng.dynamicClient = client
	eng.objInfoMap["submit"] = NewObjInfo([]string{"x"}, "ns", []schema.GroupVersionResource{{Version: "v1", Resource: "pods"}}, 0)

	require.ErrorIs(t, eng.Reset(context.Background()), context.DeadlineExceeded)

	require.Eventually(t, func() bool {
		buf := make([]byte, 1<<20)
		return !strings.Contains(string(buf[:runtime.Stack(buf, true)]), "(*Eng).Reset.func")
	}, 5*time.Second, 20*time.Millisecond, "the cleanup goroutine is still blocked")
}
