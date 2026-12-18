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

package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// request is what the test server saw of one request.
type request struct {
	method      string
	path        string
	contentType string
	workflow    config.Workflow
}

// newServer answers every request with status and sends what it saw to the
// returned channel, which holds up to 8 requests.
func newServer(t *testing.T, status int) (*httptest.Server, <-chan request) {
	t.Helper()
	seen := make(chan request, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading the request body: %v", err)
		}
		req := request{method: r.Method, path: r.URL.Path, contentType: r.Header.Get("Content-Type")}
		if err := yaml.Unmarshal(body, &req.workflow); err != nil {
			t.Errorf("decoding the request body: %v", err)
		}
		seen <- req
		w.WriteHeader(status)
		_, _ = w.Write([]byte("server says no"))
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

// drain returns the requests a server has seen so far.
func drain(seen <-chan request) []request {
	var got []request
	for {
		select {
		case req := <-seen:
			got = append(got, req)
		default:
			return got
		}
	}
}

func sleepWorkflow(name string) *config.Workflow {
	return &config.Workflow{
		Name: name,
		Tasks: []*config.Task{
			{ID: "nap", Type: "Sleep", Params: map[string]any{"timeout": "1s"}},
		},
	}
}

func TestExecWorkflow(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		status  int
		wantErr string
	}{
		{
			name:   "200 returns nil",
			status: http.StatusOK,
		},
		{
			name:    "500 returns the status",
			status:  http.StatusInternalServerError,
			wantErr: "500 Internal Server Error",
		},
		{
			name:    "400 returns the status",
			status:  http.StatusBadRequest,
			wantErr: "400 Bad Request",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, seen := newServer(t, tc.status)
			workflow := sleepWorkflow("test")

			err := execWorkflow(srv.URL+"/workflow", workflow)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}

			// The workflow is posted once, as YAML, whatever the answer.
			require.Equal(t, []request{{
				method:      http.MethodPost,
				path:        "/workflow",
				contentType: "application/x-yaml",
				workflow:    *workflow,
			}}, drain(seen))
		})
	}
}

func TestExecWorkflowUnreachable(t *testing.T) {
	t.Parallel()

	// A closed server's port refuses connections.
	srv := httptest.NewServer(http.NotFoundHandler())
	urlPath := srv.URL + "/workflow"
	srv.Close()

	err := execWorkflow(urlPath, sleepWorkflow("test"))
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), `failed to create request: Post "`+urlPath+`": `),
		"unexpected error: %v", err)
}

// setArgs makes mainInternal parse args, through a fresh flag set because it
// defines its flags on every call. Tests that use it must not run in parallel.
func setArgs(t *testing.T, args ...string) {
	t.Helper()
	oldArgs, oldFlags := os.Args, flag.CommandLine
	t.Cleanup(func() { os.Args, flag.CommandLine = oldArgs, oldFlags })
	os.Args = append([]string{"klient"}, args...)
	flag.CommandLine = flag.NewFlagSet("klient", flag.ContinueOnError)
}

// writeWorkflows writes one workflow file per name into a new directory and
// returns its path. Files are named so that they sort in the given order.
func writeWorkflows(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for i, name := range names {
		data, err := yaml.Marshal(sleepWorkflow(name))
		require.NoError(t, err)
		path := filepath.Join(dir, fmt.Sprintf("%d.yaml", i))
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	return dir
}

func TestMainInternal(t *testing.T) {
	testCases := []struct {
		name      string
		status    int
		args      func(addr, dir string) []string
		wantErr   string
		wantNames []string
	}{
		{
			name:    "missing -address",
			args:    func(_, dir string) []string { return []string{"-workflow", dir} },
			wantErr: "missing 'address' argument",
		},
		{
			// The message names the flag "workload"; the flag is -workflow.
			name:    "missing -workflow",
			args:    func(addr, _ string) []string { return []string{"-address", addr} },
			wantErr: "missing 'workflow' argument",
		},
		{
			name:      "runs every workflow in order",
			status:    http.StatusOK,
			args:      func(addr, dir string) []string { return []string{"-address", addr, "-workflow", dir} },
			wantNames: []string{"first", "second"},
		},
		{
			// An unquoted {0,1}.yaml reaches klient as two arguments.
			name: "rejects a second file outside -workflow",
			args: func(addr, dir string) []string {
				return []string{"-address", addr, "-workflow", filepath.Join(dir, "0.yaml"), filepath.Join(dir, "1.yaml")}
			},
			wantErr: "unexpected argument",
		},
		{
			name:      "stops at the first failing workflow",
			status:    http.StatusInternalServerError,
			args:      func(addr, dir string) []string { return []string{"-address", addr, "-workflow", dir} },
			wantErr:   "500 Internal Server Error",
			wantNames: []string{"first"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			srv, seen := newServer(t, tc.status)
			dir := writeWorkflows(t, "first", "second")
			setArgs(t, tc.args(srv.URL, dir)...)

			err := mainInternal()
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}

			var names []string
			for _, req := range drain(seen) {
				require.Equal(t, "/workflow", req.path)
				names = append(names, req.workflow.Name)
			}
			require.Equal(t, tc.wantNames, names)
		})
	}
}
