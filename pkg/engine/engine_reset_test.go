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
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"text/template"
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

// Cleanup deletes an object that the template names, and keeps those that the run did not create.
func TestCleanupWithoutNameFormat(t *testing.T) {
	var deleted []string
	leaving := true // the last run's cleanup is still deleting "new"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			deleted = append(deleted, r.URL.Path)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/new") && leaving:
			leaving = false
			fmt.Fprint(w, `{"apiVersion":"g/v","kind":"Queue","metadata":{"name":"new","deletionTimestamp":"2026-01-01T00:00:00Z"}}`)
			return
		case r.Method == http.MethodGet && !strings.HasSuffix(r.URL.Path, "/found"):
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
			return
		case r.Method == http.MethodPost && (strings.Contains(string(body), `"taken"`) || strings.Contains(string(body), `"leftover"`)):
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"AlreadyExists","code":409}`)
			return
		}
		fmt.Fprint(w, `{"apiVersion":"g/v","kind":"Queue","metadata":{"name":"placeholder"}}`)
	}))
	defer ts.Close()
	client, err := dynamic.NewForConfig(&rest.Config{Host: ts.URL})
	require.NoError(t, err)

	eng, err := New(nil, &CleanupInfo{Enabled: true, Timeout: 10 * time.Second}, true)
	require.NoError(t, err)
	eng.dynamicClient = client
	eng.objTypeMap["register"] = &RegisterObjParams{
		gvr:    []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "queues"}},
		objTpl: []*template.Template{template.Must(template.New("queue").Parse("apiVersion: g/v\nkind: Queue\nmetadata:\n  name: {{.name}}\n"))},
	}
	// With nameFormat, a taken name is a leftover of an earlier run, which cleanup deletes.
	eng.objTypeMap["named"] = &RegisterObjParams{
		NameFormat: "{{.name}}",
		gvr:        eng.objTypeMap["register"].gvr,
		objTpl:     []*template.Template{template.Must(template.New("named").Parse("apiVersion: g/v\nkind: Queue\nmetadata:\n  name: {{._NAME_}}\n"))},
	}
	submit := func(ref, name string, canExist bool) error {
		task := &SubmitObjTask{
			BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: name},
			submitObjTaskParams: submitObjTaskParams{RefTaskID: ref, Count: 1, CanExist: canExist, Params: map[string]interface{}{"name": name}},
			client:              client,
			accessor:            eng,
		}
		return task.Exec(context.Background())
	}
	require.NoError(t, submit("register", "new", true))
	require.NoError(t, submit("register", "found", true))
	require.ErrorContains(t, submit("register", "taken", false), "failed to create resource")
	require.ErrorContains(t, submit("named", "leftover", false), "failed to create resource")
	for _, name := range []string{"new", "found", "taken", "leftover"} {
		info, err := eng.GetObjInfo(name)
		require.NoError(t, err)
		require.Equal(t, []string{name}, info.Names)
	}

	require.NoError(t, eng.Reset(context.Background()))
	require.ElementsMatch(t, []string{"/apis/g/v/queues/new", "/apis/g/v/queues/leftover"}, deleted)
}

func TestSubmitRejectsDocumentsNamedApartWithoutNameFormat(t *testing.T) {
	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	eng.objTypeMap["register"] = &RegisterObjParams{
		gvr: []schema.GroupVersionResource{{Version: "v1", Resource: "configmaps"}, {Version: "v1", Resource: "secrets"}},
		objTpl: []*template.Template{
			template.Must(template.New("a").Parse("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n")),
			template.Must(template.New("b").Parse("apiVersion: v1\nkind: Secret\nmetadata:\n  name: b\n")),
		},
	}
	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "register", Count: 1, Params: map[string]interface{}{}},
		accessor:            eng,
	}
	require.ErrorContains(t, task.Exec(context.Background()), `Secret "b" differs from "a"`)
}
