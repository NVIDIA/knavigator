/*
 * SPDX-FileCopyrightText: Copyright (c) 2024 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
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
	"strconv"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/utils"
)

func TestNewSubmitObjTask(t *testing.T) {
	taskID := "submit"
	params := map[string]interface{}{
		"replicas":    2,
		"parallelism": 2,
		"instance":    "lnx2000",
		"command":     "sleep infinity",
		"image":       "ubuntu",
		"cpu":         "100m",
		"memory":      "512M",
		"gpu":         8,
		"teamName":    "teamName",
		"orgName":     "orgName",
		"userName":    "tester",
	}
	spec := map[string]interface{}{
		"runPolicy": map[string]interface{}{
			"coScheduling": nil,
		},
		"template": map[string]interface{}{
			"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{
					"orgName":  "orgName",
					"teamName": "teamName",
					"userName": "tester",
				},
				"labels": map[string]interface{}{
					"obj-name": "test",
					"instance": "lnx2000",
				},
			},
			"spec": map[string]interface{}{
				"containers": []interface{}{
					map[string]interface{}{
						"name":    "test",
						"args":    []interface{}{"-c", "sleep infinity"},
						"command": []interface{}{"/bin/sh"},
						"image":   "ubuntu",
						"resources": map[string]interface{}{
							"limits": map[string]interface{}{
								"cpu":            "100m",
								"memory":         "512M",
								"nvidia.com/gpu": "8",
							},
							"requests": map[string]interface{}{
								"cpu":    "100m",
								"memory": "512M",
							},
						},
					},
				},
				"replicas": 2,
			},
		},
	}
	testCases := []struct {
		name         string
		params       map[string]interface{}
		simClients   bool
		regObjParams *RegisterObjParams
		refTaskID    string
		err          string
		task         *SubmitObjTask
		objs         [][]*GenericObject
		names        []string
		podCount     int
		podRegexp    []string
	}{
		{
			name:       "Case 1: no client",
			params:     nil,
			simClients: false,
			err:        "SubmitObj/submit: DynamicClient is not set",
		},
		{
			name: "Case 2a: parsing error",
			params: map[string]interface{}{
				"count":  false,
				"params": params,
			},
			simClients: true,
			err:        "SubmitObj/submit: failed to parse parameters: yaml: unmarshal errors:\n  line 1: cannot unmarshal !!bool `false` into int",
		},
		{
			name: "Case 2b: missing refTaskId",
			params: map[string]interface{}{
				"params": params,
			},
			simClients: true,
			err:        "SubmitObj/submit: must specify refTaskId",
		},
		{
			name: "Case 2c: negative count",
			params: map[string]interface{}{
				"refTaskId": "register",
				"count":     -3,
				"params":    params,
			},
			simClients: true,
			err:        "SubmitObj/submit: 'count' must be a positive number",
		},
		{
			name: "Case 2d: negative count",
			params: map[string]interface{}{
				"refTaskId": "register",
				"count":     1,
				"params":    params,
			},
			simClients: true,
			regObjParams: &RegisterObjParams{
				Template:   "../../resources/templates/example.yml",
				NameFormat: "job{{._ENUM_}}",
			},
			err: "SubmitObj/submit: unreferenced task ID register",
		},
		{
			name: "Case 3: Valid parameters without pods",
			params: map[string]interface{}{
				"refTaskId": "register",
				"count":     1,
				"params":    params,
			},
			simClients: true,
			regObjParams: &RegisterObjParams{
				Template:   "../../resources/templates/example.yml",
				NameFormat: "job{{._ENUM_}}",
			},
			refTaskID: "register",
			task: &SubmitObjTask{
				BaseTask: BaseTask{
					taskType: TaskSubmitObj,
					taskID:   taskID,
				},
				submitObjTaskParams: submitObjTaskParams{
					RefTaskID: "register",
					Count:     1,
					Params:    params,
				},
				client: testDynamicClient,
			},
			objs: [][]*GenericObject{
				{
					{
						TypeMeta: TypeMeta{
							APIVersion: "example.com/v1",
							Kind:       "MyObject",
						},
						Metadata: objectMeta{
							Name:      "job1",
							Namespace: "default",
						},
						Spec: spec,
					},
				},
			},
			names:     []string{"job1"},
			podRegexp: []string{},
		},
		{
			name: "Case 4: Valid parameters with pods",
			params: map[string]interface{}{
				"refTaskId": "register",
				"count":     2,
				"params":    params,
			},
			simClients: true,
			regObjParams: &RegisterObjParams{
				Template:      "../../resources/templates/example.yml",
				NameFormat:    "job{{._ENUM_}}",
				PodNameFormat: "{{._NAME_}}-test-[0-9]+",
				PodCount:      "{{.replicas}}",
			},
			refTaskID: "register",
			task: &SubmitObjTask{
				BaseTask: BaseTask{
					taskType: TaskSubmitObj,
					taskID:   taskID,
				},
				submitObjTaskParams: submitObjTaskParams{
					RefTaskID: "register",
					Count:     2,
					Params:    params,
				},
				client: testDynamicClient,
			},
			objs: [][]*GenericObject{
				{
					{
						TypeMeta: TypeMeta{
							APIVersion: "example.com/v1",
							Kind:       "MyObject",
						},
						Metadata: objectMeta{
							Name:      "job1",
							Namespace: "default",
						},
						Spec: spec,
					},
				},
				{
					{
						TypeMeta: TypeMeta{
							APIVersion: "example.com/v1",
							Kind:       "MyObject",
						},
						Metadata: objectMeta{
							Name:      "job2",
							Namespace: "default",
						},
						Spec: spec,
					},
				},
			},
			names:     []string{"job1", "job2"},
			podCount:  4,
			podRegexp: []string{"job1-test-[0-9]+", "job2-test-[0-9]+"},
		},
		{
			name: "Case 5: Pod count evaluation",
			params: map[string]interface{}{
				"refTaskId": "register",
				"canExist":  true,
				"count":     2,
				"params":    params,
			},
			simClients: true,
			regObjParams: &RegisterObjParams{
				Template:      "../../resources/templates/example.yml",
				NameFormat:    "job{{._ENUM_}}",
				PodNameFormat: "{{._NAME_}}-test-[0-9]+",
				PodCount:      "{{.replicas}} * {{.parallelism}}",
			},
			refTaskID: "register",
			task: &SubmitObjTask{
				BaseTask: BaseTask{
					taskType: TaskSubmitObj,
					taskID:   taskID,
				},
				submitObjTaskParams: submitObjTaskParams{
					RefTaskID: "register",
					Count:     2,
					CanExist:  true,
					Params:    params,
				},
				client: testDynamicClient,
			},
			objs: [][]*GenericObject{
				{
					{
						TypeMeta: TypeMeta{
							APIVersion: "example.com/v1",
							Kind:       "MyObject",
						},
						Metadata: objectMeta{
							Name:      "job1",
							Namespace: "default",
						},
						Spec: spec,
					},
				},
				{
					{
						TypeMeta: TypeMeta{
							APIVersion: "example.com/v1",
							Kind:       "MyObject",
						},
						Metadata: objectMeta{
							Name:      "job2",
							Namespace: "default",
						},
						Spec: spec,
					},
				},
			},
			names:     []string{"job1", "job2"},
			podCount:  8,
			podRegexp: []string{"job1-test-[0-9]+", "job2-test-[0-9]+"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			utils.SetObjectID(0)

			eng, err := New(nil, nil, tc.simClients)
			require.NoError(t, err)

			if len(tc.refTaskID) != 0 {
				eng.objTypeMap[tc.refTaskID] = tc.regObjParams
			}

			runnable, err := eng.GetTask(&config.Task{
				ID:     taskID,
				Type:   TaskSubmitObj,
				Params: tc.params,
			})
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				require.Nil(t, tc.task)
			} else {
				tc.task.accessor = eng
				require.NoError(t, err)
				require.NotNil(t, tc.task)

				task := runnable.(*SubmitObjTask)
				delete(task.Params, "_NAME_")
				delete(task.Params, "_ENUM_")

				require.Equal(t, tc.task, task)

				tc.regObjParams.objTpl = make([]*template.Template, 1)
				tc.regObjParams.objTpl[0], err = template.ParseFiles(tc.regObjParams.Template)
				require.NoError(t, err)

				if len(tc.regObjParams.PodNameFormat) != 0 {
					tc.regObjParams.podNameTpl, err = template.New("podname").Parse(tc.regObjParams.PodNameFormat)
					require.NoError(t, err)
				}

				if len(tc.regObjParams.PodCount) != 0 {
					tc.regObjParams.podCountTpl, err = template.New("podcount").Parse(tc.regObjParams.PodCount)
					require.NoError(t, err)
				}

				objs, names, podCount, podRegexp, err := task.getGenericObjects(tc.regObjParams)
				require.NoError(t, err)
				require.Equal(t, tc.objs, objs)
				require.Equal(t, tc.names, names)
				require.Equal(t, tc.podCount, podCount)
				require.Equal(t, tc.podRegexp, podRegexp)
			}
		})
	}
}

// A backslash in podNameFormat, as in the "{{._NAME_}}-\d+-\S+" example, reaches the regexp unchanged.
func TestGetGenericObjectsKeepsPodNameEscapes(t *testing.T) {
	podNameTpl, err := template.New("podname").Parse(`{{._NAME_}}-\d+-\S+`)
	require.NoError(t, err)
	task := &SubmitObjTask{submitObjTaskParams: submitObjTaskParams{Count: 1, Params: map[string]interface{}{}}}

	_, _, _, podRegexp, err := task.getGenericObjects(&RegisterObjParams{NameFormat: "job1", podNameTpl: podNameTpl})
	require.NoError(t, err)
	require.Equal(t, []string{`job1-\d+-\S+`}, podRegexp)
	require.Regexp(t, podRegexp[0], "job1-0-abcde")
}

// With canExist, an object that already exists must be skipped while the
// remaining objects are still created and the task info is registered.
func TestSubmitObjTaskExecCanExistContinues(t *testing.T) {
	const jobJSON = `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`
	var mu sync.Mutex
	var created []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			// Objects with an even numeric suffix already exist.
			name := path.Base(r.URL.Path)
			if n, err := strconv.Atoi(name[len("job"):]); err == nil && n%2 == 0 {
				fmt.Fprint(w, jobJSON)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
			return
		}
		if r.Method == http.MethodPost {
			mu.Lock()
			created = append(created, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		}
		fmt.Fprint(w, jobJSON)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "job{{._ENUM_}}",
	}

	// Names come from a global counter, so one of the two consecutive names is
	// even and pre-existing regardless of the starting value.
	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "reg", Count: 2, CanExist: true, Params: map[string]interface{}{"class": "training", "traceDigest": "b5a2887c4f7c"}},
		client:              client,
		accessor:            eng,
	}
	require.NoError(t, task.Exec(context.Background()))

	mu.Lock()
	require.Len(t, created, 1, "exactly the missing object is created, the existing one is skipped")
	mu.Unlock()
	info, err := eng.GetObjInfo("submit")
	require.NoError(t, err, "task info is registered even when objects already exist")
	require.Len(t, info.Names, 2)
	require.Equal(t, "training", info.Class)
	require.Equal(t, "b5a2887c4f7c", info.Trace, "results read the trace digest from the task info")
}

// Cleanup deletes what ObjInfos lists, so objects created before a failed Create must be listed.
func TestSubmitObjTaskExecTracksObjectsCreatedBeforeAFailure(t *testing.T) {
	const jobJSON = `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`
	var posts int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
			return
		}
		posts++
		if posts == 2 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"InternalError","code":500}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, jobJSON)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "job{{._ENUM_}}",
	}

	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "reg", Count: 3, Params: map[string]interface{}{}},
		client:              client,
		accessor:            eng,
	}
	require.ErrorContains(t, task.Exec(context.Background()), "failed to create resource")

	info, err := eng.GetObjInfo("submit")
	require.NoError(t, err, "the objects created before the failure are tracked")
	require.Len(t, info.Names, 2, "the created object and the one that failed")
	require.Equal(t, "default", info.Namespace)
}

// A document that renders empty is an error, not a nil object that Exec would dereference.
func TestGetGenericObjectsRejectsAnEmptyDocument(t *testing.T) {
	objTpl, err := template.New("cm").Parse("{{if .withcm}}\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n{{end}}\n")
	require.NoError(t, err)
	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{Count: 1, Params: map[string]interface{}{"withcm": false}},
	}

	_, _, _, _, err = task.getGenericObjects(&RegisterObjParams{objTpl: []*template.Template{objTpl}})
	require.EqualError(t, err, "SubmitObj/submit: document 1 of the template renders no object")
}

// A task without a 'params' map must still submit objects whose names come
// from nameFormat, since generating the names adds _ENUM_ to the params.
func TestSubmitObjTaskExecWithoutParams(t *testing.T) {
	const jobJSON = `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`
	var mu sync.Mutex
	var created []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			mu.Lock()
			created = append(created, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		}
		fmt.Fprint(w, jobJSON)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "job{{._ENUM_}}",
	}

	task, err := newSubmitObjTask(client, eng, &config.Task{
		ID:     "submit",
		Type:   TaskSubmitObj,
		Params: map[string]interface{}{"refTaskId": "reg", "count": 2},
	})
	require.NoError(t, err)
	require.NoError(t, task.Exec(context.Background()))

	mu.Lock()
	require.Len(t, created, 2)
	mu.Unlock()
	info, err := eng.GetObjInfo("submit")
	require.NoError(t, err)
	require.Len(t, info.Names, 2)
}

// A ConfigMap has data and no spec. SubmitObj must send the data and leave the spec out.
func TestSubmitObjTaskExecSendsFieldsOtherThanSpec(t *testing.T) {
	var mu sync.Mutex
	var body map[string]interface{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		}
		fmt.Fprint(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"default"}}`)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Version: "v1"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("cm").Parse("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\ndata:\n  key: value\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:    []schema.GroupVersionResource{{Version: "v1", Resource: "configmaps"}},
		objTpl: []*template.Template{tpl},
	}

	task, err := newSubmitObjTask(client, eng, &config.Task{
		ID:     "submit",
		Type:   TaskSubmitObj,
		Params: map[string]interface{}{"refTaskId": "reg", "count": 1},
	})
	require.NoError(t, err)
	require.NoError(t, task.Exec(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, map[string]interface{}{"key": "value"}, body["data"])
	require.NotContains(t, body, "spec")
}

// Results group jobs by the account and weight that SubmitObj records, from SubmitTrace or from a
// workflow, where YAML gives a whole number as an int. A weight outside 0.000001 to 1000000 fails.
func TestSubmitObjRecordsAccount(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`)
	}))
	defer ts.Close()
	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "job{{._ENUM_}}",
	}

	for in, shown := range map[string]string{"0": "0", "-2": "-2", ".nan": "NaN", ".inf": "+Inf", "two": `"two"`, `"2"`: `"2"`,
		"1000001": "1000001", "0.00000099": "9.9e-07"} {
		var params map[string]interface{}
		require.NoError(t, yaml.Unmarshal([]byte("refTaskId: reg\nparams: {fairShareWeight: "+in+"}"), &params))
		_, err := newSubmitObjTask(client, eng, &config.Task{ID: "bad", Type: TaskSubmitObj, Params: params})
		require.EqualError(t, err, "SubmitObj/bad: 'fairShareWeight' is "+shown+"; it must be a number from 0.000001 to 1000000")
	}
	for in, want := range map[string]float64{"2": 2, "1.5": 1.5, "1000000": 1e6, "0.000001": 1e-6} {
		var params map[string]interface{}
		require.NoError(t, yaml.Unmarshal([]byte("refTaskId: reg\nparams: {account: research, fairShareWeight: "+in+"}"), &params))
		task, err := newSubmitObjTask(client, eng, &config.Task{ID: "submit-" + in, Type: TaskSubmitObj, Params: params})
		require.NoError(t, err)
		require.NoError(t, task.Exec(context.Background()))
		info, err := eng.GetObjInfo("submit-" + in)
		require.NoError(t, err)
		require.Equal(t, "research", info.Account)
		require.Equal(t, want, info.FairShareWeight, in)
	}

	plain, err := newSubmitObjTask(client, eng, &config.Task{ID: "plain", Type: TaskSubmitObj, Params: map[string]interface{}{"refTaskId": "reg"}})
	require.NoError(t, err)
	require.NoError(t, plain.Exec(context.Background()))
	info, err := eng.GetObjInfo("plain")
	require.NoError(t, err)
	require.Equal(t, "", info.Account, "a job without an account stays out of share_by_account")
	require.Zero(t, info.FairShareWeight)

	var params map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte("refTaskId: reg\nparams: {account: 1001}"), &params))
	numeric, err := newSubmitObjTask(client, eng, &config.Task{ID: "numeric", Type: TaskSubmitObj, Params: params})
	require.NoError(t, err)
	require.NoError(t, numeric.Exec(context.Background()))
	info, err = eng.GetObjInfo("numeric")
	require.NoError(t, err)
	require.Equal(t, "1001", info.Account, "SubmitTrace gives the same account as text")

	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "trace-1"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "reg", Count: 1, Params: map[string]interface{}{"account": "batch", "fairShareWeight": 0.25}},
		client:              client,
		accessor:            eng,
	}
	require.NoError(t, task.Exec(context.Background()))
	info, err = eng.GetObjInfo("trace-1")
	require.NoError(t, err)
	require.Equal(t, 0.25, info.FairShareWeight, "SubmitTrace passes a float")
}

func TestConvertMap(t *testing.T) {
	in := map[interface{}]interface{}{
		"name": "a",
		1:      "int key",
		"list": []interface{}{
			map[interface{}]interface{}{"x": true},
			"plain",
		},
		"nested": map[string]interface{}{
			"inner": map[interface{}]interface{}{"y": 2},
		},
	}

	want := map[string]interface{}{
		"name": "a",
		"1":    "int key",
		"list": []interface{}{
			map[string]interface{}{"x": true},
			"plain",
		},
		"nested": map[string]interface{}{
			"inner": map[string]interface{}{"y": 2},
		},
	}

	require.Equal(t, want, convertMap(in))
	require.Equal(t, "text", convertMap("text"))
	require.Nil(t, convertMap(nil))
}

// With canExist, -cleanup must delete exactly the objects the run created.
// An object that was already there belongs to someone else, so the cleanup
// path leaves it alone. Each name maps to one object per registered template,
// so the skip is tracked per name and per GVR. The pre-existing set is not its own
// transpose, so swapping the name and GVR indexes changes what is deleted.
func TestSubmitObjTaskCleanupSkipsPreExisting(t *testing.T) {
	const objJSON = `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`
	// Paths of the objects that exist before the run.
	existing := map[string]bool{
		"/apis/g/v/namespaces/default/jobs/job2": true,
	}
	var mu sync.Mutex
	var deleted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			if !existing[r.URL.Path] {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
				return
			}
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			mu.Lock()
			deleted = append(deleted, r.URL.Path)
			mu.Unlock()
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
			return
		}
		fmt.Fprint(w, objJSON)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, &CleanupInfo{Enabled: true, Timeout: 10 * time.Second}, true)
	require.NoError(t, err)
	// The cleanup path deletes through the engine's own client.
	eng.dynamicClient = client
	jobTpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	widgetTpl := template.Must(template.New("widget").Parse("apiVersion: g/v\nkind: Widget\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr: []schema.GroupVersionResource{
			{Group: "g", Version: "v", Resource: "jobs"},
			{Group: "g", Version: "v", Resource: "widgets"},
		},
		objTpl:     []*template.Template{jobTpl, widgetTpl},
		NameFormat: "job{{._ENUM_}}",
	}

	utils.SetObjectID(0)
	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "reg", Count: 2, CanExist: true, Params: map[string]interface{}{}},
		client:              client,
		accessor:            eng,
	}
	require.NoError(t, task.Exec(context.Background()))

	info, err := eng.GetObjInfo("submit")
	require.NoError(t, err)
	require.Equal(t, []string{"job1", "job2"}, info.Names, "pre-existing objects stay visible to later tasks")

	require.NoError(t, eng.Reset(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{
		"/apis/g/v/namespaces/default/jobs/job1",
		"/apis/g/v/namespaces/default/widgets/job1",
		"/apis/g/v/namespaces/default/widgets/job2",
	}, deleted, "cleanup deletes the created objects and only those")
}

// A Create that fails after canExist found an object present must not hand
// that object to cleanup: the partial info keeps the skip.
func TestSubmitObjTaskCleanupSkipsPreExistingAfterAFailure(t *testing.T) {
	const objJSON = `{"apiVersion":"g/v","kind":"Job","metadata":{"name":"placeholder","namespace":"default"}}`
	var mu sync.Mutex
	var deleted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			if r.URL.Path != "/apis/g/v/namespaces/default/jobs/job1" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`)
				return
			}
		case http.MethodPost:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"InternalError","code":500}`)
			return
		case http.MethodDelete:
			mu.Lock()
			deleted = append(deleted, r.URL.Path)
			mu.Unlock()
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
			return
		}
		fmt.Fprint(w, objJSON)
	}))
	defer ts.Close()

	cfg := &rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{GroupVersion: &schema.GroupVersion{Group: "g", Version: "v"}}}
	client, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)

	eng, err := New(nil, &CleanupInfo{Enabled: true, Timeout: 10 * time.Second}, true)
	require.NoError(t, err)
	eng.dynamicClient = client
	tpl := template.Must(template.New("job").Parse("apiVersion: g/v\nkind: Job\nmetadata:\n  name: {{._NAME_}}\n  namespace: default\nspec: {}\n"))
	eng.objTypeMap["reg"] = &RegisterObjParams{
		gvr:        []schema.GroupVersionResource{{Group: "g", Version: "v", Resource: "jobs"}},
		objTpl:     []*template.Template{tpl},
		NameFormat: "job{{._ENUM_}}",
	}

	utils.SetObjectID(0)
	task := &SubmitObjTask{
		BaseTask:            BaseTask{taskType: TaskSubmitObj, taskID: "submit"},
		submitObjTaskParams: submitObjTaskParams{RefTaskID: "reg", Count: 2, CanExist: true, Params: map[string]interface{}{}},
		client:              client,
		accessor:            eng,
	}
	require.ErrorContains(t, task.Exec(context.Background()), "failed to create resource")

	require.NoError(t, eng.Reset(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"/apis/g/v/namespaces/default/jobs/job2"}, deleted,
		"cleanup deletes the object whose Create failed and keeps the one that was already there")
}
