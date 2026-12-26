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

package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/engine"
)

// sleepWorkflow holds one Sleep task, which needs no Kubernetes client, so a
// real engine can run it. The handler cannot return before sleepTimeout.
const (
	sleepTimeout  = 20 * time.Millisecond
	sleepWorkflow = `name: sleep
tasks:
- id: nap
  type: Sleep
  params:
    timeout: 20ms
`
)

// errReader fails every read, as a client that drops the connection while
// sending the body does.
type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("connection reset")
}

func newEngine(t *testing.T) *engine.Eng {
	t.Helper()
	eng, err := engine.New(nil, nil, false)
	require.NoError(t, err)
	return eng
}

func TestWorkflowHandler(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		method     string
		body       io.Reader
		wantCode   int
		wantBody   string
		minElapsed time.Duration
	}{
		{
			name:       "POST with a valid workflow runs it and returns 200",
			method:     http.MethodPost,
			body:       strings.NewReader(sleepWorkflow),
			wantCode:   http.StatusOK,
			minElapsed: sleepTimeout,
		},
		{
			name:     "POST with an empty body runs an empty workflow and returns 200",
			method:   http.MethodPost,
			body:     http.NoBody,
			wantCode: http.StatusOK,
		},
		{
			name:     "GET is rejected with 405",
			method:   http.MethodGet,
			body:     http.NoBody,
			wantCode: http.StatusMethodNotAllowed,
			wantBody: "Invalid request method\n",
		},
		{
			name:     "PUT is rejected with 405",
			method:   http.MethodPut,
			body:     strings.NewReader(sleepWorkflow),
			wantCode: http.StatusMethodNotAllowed,
			wantBody: "Invalid request method\n",
		},
		{
			name:     "malformed YAML returns 400",
			method:   http.MethodPost,
			body:     strings.NewReader("tasks: ["),
			wantCode: http.StatusBadRequest,
			wantBody: "Invalid YAML format\n",
		},
		{
			name:     "YAML that is not a workflow returns 400",
			method:   http.MethodPost,
			body:     strings.NewReader("tasks: not-a-list"),
			wantCode: http.StatusBadRequest,
			wantBody: "Invalid YAML format\n",
		},
		{
			name:     "unreadable body returns 400",
			method:   http.MethodPost,
			body:     errReader{},
			wantCode: http.StatusBadRequest,
			wantBody: "Unable to read request body\n",
		},
		{
			name:     "body over the limit returns 413",
			method:   http.MethodPost,
			body:     strings.NewReader("#" + strings.Repeat("x", maxBodyBytes)),
			wantCode: http.StatusRequestEntityTooLarge,
			wantBody: "Request body too large\n",
		},
		{
			name:     "workflow that fails returns 500 with the engine error",
			method:   http.MethodPost,
			body:     strings.NewReader("name: bad\ntasks:\n- id: t1\n  type: Bogus\n"),
			wantCode: http.StatusInternalServerError,
			wantBody: "unsupported task type \"Bogus\"\n",
		},
		{
			name:     "workflow with an empty task returns 500",
			method:   http.MethodPost,
			body:     strings.NewReader("name: bad\ntasks:\n- \n"),
			wantCode: http.StatusInternalServerError,
			wantBody: "empty task\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newWorkflowHandler(newEngine(t))
			req := httptest.NewRequest(tc.method, "/workflow", tc.body)
			rec := httptest.NewRecorder()

			start := time.Now()
			h.ServeHTTP(rec, req)
			elapsed := time.Since(start)

			require.Equal(t, tc.wantCode, rec.Code)
			require.Equal(t, tc.wantBody, rec.Body.String())
			require.GreaterOrEqual(t, elapsed, tc.minElapsed)
		})
	}
}

// Two requests at once run one after the other, because the Reset that ends one run clears the
// registered types and objects of the other.
func TestWorkflowHandlerRunsOneRequestAtATime(t *testing.T) {
	t.Parallel()

	h := newWorkflowHandler(newEngine(t))
	workflow := strings.Replace(sleepWorkflow, "20ms", "200ms", 1)
	codes := make(chan int, 2)
	start := time.Now()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/workflow", strings.NewReader(workflow)))
			codes <- rec.Code
		})
	}
	wg.Wait()

	require.GreaterOrEqual(t, time.Since(start), 400*time.Millisecond)
	require.Equal(t, http.StatusOK, <-codes)
	require.Equal(t, http.StatusOK, <-codes)
}

// panicEngine panics in every task, as a task with a bug does.
type panicEngine struct{}

func (panicEngine) RunTask(context.Context, *config.Task) error { panic("task bug") }
func (panicEngine) Reset(context.Context) error                 { return nil }
func (panicEngine) DeleteAllObjects(context.Context)            {}

// A request whose task panics must not keep the next request waiting forever. net/http recovers
// the panic of a handler, so the server goes on.
func TestWorkflowHandlerRunsAfterAPanic(t *testing.T) {
	t.Parallel()

	h := newWorkflowHandler(panicEngine{})
	post := func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/workflow", strings.NewReader(sleepWorkflow)))
	}
	require.Panics(t, post)

	done := make(chan struct{})
	go func() {
		defer close(done)
		assert.Panics(t, post)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second request still waits for the first")
	}
}

// countEngine counts the tasks and resets it runs.
type countEngine struct{ calls atomic.Int32 }

func (e *countEngine) RunTask(context.Context, *config.Task) error { e.calls.Add(1); return nil }
func (e *countEngine) Reset(context.Context) error                 { e.calls.Add(1); return nil }
func (e *countEngine) DeleteAllObjects(context.Context)            {}

// A request canceled while it waits for the running workflow, or before, runs nothing: some tasks,
// such as RegisterObj, ignore the context and would hold up the requests behind it.
func TestWorkflowHandlerSkipsCanceledRequests(t *testing.T) {
	t.Parallel()

	eng := &countEngine{}
	h := newWorkflowHandler(eng)
	ctx, cancel := context.WithCancel(context.Background())
	post := func() {
		req := httptest.NewRequest(http.MethodPost, "/workflow", strings.NewReader(sleepWorkflow)).WithContext(ctx)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	h.slot <- struct{}{} // another workflow runs
	done := make(chan struct{})
	go func() {
		defer close(done)
		post()
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled request still waits for the running workflow")
	}
	<-h.slot

	// With the slot free, select picks either case, so post a few times.
	for range 10 {
		post()
	}
	require.Zero(t, eng.calls.Load())
}

// TestNew checks the address and the routes of the server New builds. The
// /workflow endpoint has no authentication today: a change that adds it is
// expected to update the first case.
func TestNew(t *testing.T) {
	t.Parallel()

	srv := New(newEngine(t), "", 8080)
	require.Equal(t, ":8080", srv.s.Addr)
	require.Equal(t, "127.0.0.1:8080", New(newEngine(t), "127.0.0.1", 8080).s.Addr)
	require.Equal(t, "[::1]:8080", New(newEngine(t), "::1", 8080).s.Addr)
	require.Equal(t, readHeaderTimeout, srv.s.ReadHeaderTimeout)

	testCases := []struct {
		name     string
		method   string
		path     string
		body     string
		wantCode int
	}{
		{
			name:     "POST /workflow without credentials runs the workflow",
			method:   http.MethodPost,
			path:     "/workflow",
			body:     sleepWorkflow,
			wantCode: http.StatusOK,
		},
		{
			name:     "GET /workflow reaches the workflow handler",
			method:   http.MethodGet,
			path:     "/workflow",
			wantCode: http.StatusMethodNotAllowed,
		},
		{
			name:     "other paths are not served",
			method:   http.MethodPost,
			path:     "/",
			body:     sleepWorkflow,
			wantCode: http.StatusNotFound,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			srv.s.Handler.ServeHTTP(rec, req)
			require.Equal(t, tc.wantCode, rec.Code)
		})
	}
}

// TestRunReturnsListenError uses an invalid port, so ListenAndServe fails
// before it binds anything and Run returns that error instead of serving
// until a signal arrives.
func TestRunReturnsListenError(t *testing.T) {
	t.Parallel()

	srv := New(newEngine(t), "", -1)
	require.EqualError(t, srv.Run(), "listen tcp: address -1: invalid port")
}
