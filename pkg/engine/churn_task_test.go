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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/NVIDIA/knavigator/pkg/config"
)

func TestNewChurnTask(t *testing.T) {
	testCases := []struct {
		name   string
		params map[string]interface{}
		err    string
		task   churnTaskParams
	}{
		{
			name:   "missing refTaskId",
			params: map[string]interface{}{"mode": "create"},
			err:    "Churn/churn: must specify refTaskId",
		},
		{
			name:   "bad mode",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "update"},
			err:    `Churn/churn: 'mode' must be "create" or "recreate"`,
		},
		{
			name:   "negative count",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "create", "count": -1},
			err:    "Churn/churn: 'count' cannot be negative",
		},
		{
			name:   "recreate without count",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "recreate"},
			err:    `Churn/churn: 'count' must be positive in "recreate" mode`,
		},
		{
			name:   "negative interval",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "create", "interval": "-1s"},
			err:    "Churn/churn: 'interval' cannot be negative",
		},
		{
			name:   "defaults",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "create"},
			task: churnTaskParams{RefTaskID: "reg", Mode: ChurnCreate, Interval: 500 * time.Millisecond,
				Params: map[string]interface{}{}},
		},
		{
			name: "recreate",
			params: map[string]interface{}{"refTaskId": "reg", "mode": "recreate", "count": 3, "interval": "1s",
				"params": map[string]interface{}{"namespace": "churn"}},
			task: churnTaskParams{RefTaskID: "reg", Mode: ChurnRecreate, Interval: time.Second, Count: 3,
				Params: map[string]interface{}{"namespace": "churn"}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			task, err := newChurnTask(testDynamicClient, nil, nil,
				&config.Task{ID: "churn", Type: TaskChurn, Params: tc.params})
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.task, task.churnTaskParams)
		})
	}

	_, err := newChurnTask(nil, nil, nil, &config.Task{ID: "churn", Type: TaskChurn})
	require.EqualError(t, err, "Churn/churn: DynamicClient is not set")
}

// churnServer is an API server that keeps the set of live objects.
type churnServer struct {
	mu      sync.Mutex
	live    map[string]bool
	created int
	deleted int
}

func newChurnEngine(t *testing.T) (*Eng, *dynamic.DynamicClient, *churnServer) {
	srv := &churnServer{live: map[string]bool{}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		srv.mu.Lock()
		defer srv.mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			var obj struct {
				Metadata struct{ Name string } `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&obj)
			srv.live[obj.Metadata.Name] = true
			srv.created++
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"apiVersion":"g/v","kind":"Job","metadata":{"name":%q}}`, obj.Metadata.Name)
		case http.MethodDelete:
			delete(srv.live, path.Base(r.URL.Path))
			srv.deleted++
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
		}
	}))
	t.Cleanup(ts.Close)

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "churn{{._ENUM_}}",
	}
	return eng, client, srv
}

func (srv *churnServer) counts() (live, created, deleted int) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return len(srv.live), srv.created, srv.deleted
}

// Recreate mode never has more than count objects alive, deletes the ones it created, and the
// engine reset removes whatever is left.
func TestChurnTaskRecreate(t *testing.T) {
	eng, client, srv := newChurnEngine(t)
	task, err := newChurnTask(client, eng, eng.startBackground, &config.Task{ID: "churn", Type: TaskChurn,
		Params: map[string]interface{}{"refTaskId": "reg", "mode": "recreate", "count": 2, "interval": "5ms"}})
	require.NoError(t, err)
	require.NoError(t, task.Exec(context.Background()))

	require.Eventually(t, func() bool {
		_, _, deleted := srv.counts()
		return deleted >= 4
	}, 5*time.Second, 5*time.Millisecond)
	live, created, _ := srv.counts()
	require.LessOrEqual(t, live, 2)
	require.GreaterOrEqual(t, created, 4)

	require.NoError(t, eng.Reset(context.Background()))
	live, created, deleted := srv.counts()
	require.Zero(t, live)
	require.Equal(t, created, deleted)
}

// Create mode stops at count, and cancelling the workflow context stops the loop and deletes
// every object it made.
func TestChurnTaskCreateStopsOnCancel(t *testing.T) {
	eng, client, srv := newChurnEngine(t)
	task, err := newChurnTask(client, eng, eng.startBackground, &config.Task{ID: "churn", Type: TaskChurn,
		Params: map[string]interface{}{"refTaskId": "reg", "mode": "create", "count": 3, "interval": "5ms"}})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, task.Exec(ctx))
	require.Eventually(t, func() bool {
		_, created, _ := srv.counts()
		return created == 3
	}, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	live, created, deleted := srv.counts()
	require.Equal(t, 3, live)
	require.Equal(t, 3, created)
	require.Zero(t, deleted)

	cancel()
	require.Eventually(t, func() bool {
		live, _, _ := srv.counts()
		return live == 0
	}, 5*time.Second, 5*time.Millisecond)
	// Reset still waits on the stopped loop without hanging.
	require.NoError(t, eng.Reset(context.Background()))
	_, _, deleted = srv.counts()
	require.Equal(t, 3, deleted)
}

func TestChurnTaskNeedsNameFormat(t *testing.T) {
	eng, client, _ := newChurnEngine(t)
	eng.objTypeMap["reg"].NameFormat = ""
	task, err := newChurnTask(client, eng, eng.startBackground, &config.Task{ID: "churn", Type: TaskChurn,
		Params: map[string]interface{}{"refTaskId": "reg", "mode": "create"}})
	require.NoError(t, err)
	require.EqualError(t, task.Exec(context.Background()),
		"Churn/churn: churn objects must specify 'nameFormat' during object registration")
}
