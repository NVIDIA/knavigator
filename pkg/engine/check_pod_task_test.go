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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/utils"
)

func TestCheckPodParams(t *testing.T) {
	taskID := "check"
	testCases := []struct {
		name       string
		simClients bool
		params     map[string]interface{}
		refTaskId  string
		err        string
		task       *CheckPodTask
	}{
		{
			name:   "Case 1a: no k8s client",
			params: nil,
			err:    "CheckPod/check: Kubernetes client is not set",
		},
		{
			name:       "Case 1b: no parameters map",
			simClients: true,
			params:     nil,
			err:        "CheckPod/check: missing parameter 'refTaskId'",
		},
		{
			name:       "Case 2: invalid input",
			simClients: true,
			params: map[string]interface{}{
				"refTaskId": []string{"1000"},
			},
			err: "CheckPod/check: failed to parse parameters: yaml: unmarshal errors:\n  line 2: cannot unmarshal !!seq into string",
		},
		{
			name:       "Case 3a: missing state",
			simClients: true,
			params: map[string]interface{}{
				"refTaskId": "step1",
			},
			err: "CheckPod/check: missing parameters 'status' and/or 'nodeLabels'",
		},
		{
			name:       "Case 3b: count with timeout",
			simClients: true,
			params: map[string]interface{}{
				"refTaskId": "step1",
				"status":    "Running",
				"count":     0,
				"timeout":   "1m",
			},
			err: "CheckPod/check: 'count' must not be negative, and needs 'status' and no 'timeout'",
		},
		{
			name:       "Case 4: missing task reference",
			simClients: true,
			params: map[string]interface{}{
				"refTaskId":  "step1",
				"status":     "Running",
				"nodeLabels": map[string]string{"l1": "v1", "l2": "v2"},
				"timeout":    "1m",
			},
			err: "CheckPod/check: unreferenced task ID step1",
		},
		{
			name:       "Case 5: valid parameters",
			simClients: true,
			params: map[string]interface{}{
				"refTaskId":  "step1",
				"status":     "Running",
				"nodeLabels": map[string]string{"l1": "v1", "l2": "v2"},
				"timeout":    "1m",
			},
			refTaskId: "step1",
			task: &CheckPodTask{
				BaseTask: BaseTask{
					taskType: TaskCheckPod,
					taskID:   taskID,
				},
				checkPodTaskParams: checkPodTaskParams{
					RefTaskID:  "step1",
					Status:     "Running",
					NodeLabels: map[string]string{"l1": "v1", "l2": "v2"},
					Timeout:    time.Minute,
				},
				client: testK8sClient,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			eng, err := New(nil, nil, tc.simClients)
			require.NoError(t, err)
			if len(tc.refTaskId) != 0 {
				eng.objInfoMap[tc.refTaskId] = nil
			}
			task, err := eng.GetTask(&config.Task{
				ID:     taskID,
				Type:   TaskCheckPod,
				Params: tc.params,
			})
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				require.Nil(t, tc.task)
			} else {
				tc.task.accessor = eng
				require.NoError(t, err)
				require.NotNil(t, tc.task)
				require.Equal(t, tc.task, task)
			}
		})
	}
}

func TestVerifyPod(t *testing.T) {
	pod := func(name string, phase v1.PodPhase) *v1.Pod {
		return &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: v1.PodStatus{Phase: phase}}
	}
	re := []*regexp.Regexp{regexp.MustCompile(`^job-`)}
	newTask := func() *CheckPodTask {
		return &CheckPodTask{
			BaseTask:           BaseTask{taskType: TaskCheckPod, taskID: "check"},
			checkPodTaskParams: checkPodTaskParams{Status: string(v1.PodRunning)},
		}
	}

	t.Run("rejects an object that is not a pod", func(t *testing.T) {
		errs := make(chan error, 1)
		newTask().verifyPod(context.Background(), re, utils.NewSyncMap(), 1, "pod", errs)
		require.EqualError(t, <-errs, "CheckPod/check: unexpected object type string, expected *v1.Pod")
	})

	t.Run("ignores pods that do not match or have another status", func(t *testing.T) {
		errs := make(chan error, 1)
		podMap := utils.NewSyncMap()
		task := newTask()
		task.verifyPod(context.Background(), re, podMap, 1, pod("other-0", v1.PodRunning), errs)
		task.verifyPod(context.Background(), re, podMap, 1, pod("job-0", v1.PodPending), errs)
		require.Empty(t, errs)
		require.Zero(t, podMap.Size())
	})

	t.Run("reports success once, when every pod is counted", func(t *testing.T) {
		errs := make(chan error, 3)
		podMap := utils.NewSyncMap()
		task := newTask()
		task.verifyPod(context.Background(), re, podMap, 2, pod("job-0", v1.PodRunning), errs)
		task.verifyPod(context.Background(), re, podMap, 2, pod("job-0", v1.PodRunning), errs)
		require.Empty(t, errs)
		require.Equal(t, 1, podMap.Size())

		task.verifyPod(context.Background(), re, podMap, 2, pod("job-1", v1.PodRunning), errs)
		require.Len(t, errs, 1)
		require.NoError(t, <-errs)

		task.verifyPod(context.Background(), re, podMap, 2, pod("job-1", v1.PodRunning), errs)
		require.Empty(t, errs)
	})
}

func TestVerifyLabelsChecksFinishedPods(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","labels":{"zone":"b"}}}`)
	}))
	defer ts.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL})
	require.NoError(t, err)

	task := &CheckPodTask{
		BaseTask:           BaseTask{taskType: TaskCheckPod, taskID: "check"},
		checkPodTaskParams: checkPodTaskParams{Status: string(v1.PodSucceeded), NodeLabels: map[string]string{"zone": "a"}},
		client:             client,
	}
	pod := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job-0"}, Spec: v1.PodSpec{NodeName: "n1"}, Status: v1.PodStatus{Phase: v1.PodSucceeded}}
	require.EqualError(t, task.verifyLabels(context.Background(), pod),
		"CheckPod/check: pod 'job-0' was scheduled on node 'n1' without label 'zone=a'")

	// A pod that was never bound has no node to check.
	pod.Spec.NodeName = ""
	require.NoError(t, task.verifyLabels(context.Background(), pod))
}

// watchPods reads one result and returns, so a handler that reports after that must not block.
func TestVerifyPodDoesNotBlockOnAFullChannel(t *testing.T) {
	re := []*regexp.Regexp{regexp.MustCompile(`^job-`)}
	task := &CheckPodTask{
		BaseTask:           BaseTask{taskType: TaskCheckPod, taskID: "check"},
		checkPodTaskParams: checkPodTaskParams{Status: string(v1.PodRunning)},
	}
	running := &v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "job-0"}, Status: v1.PodStatus{Phase: v1.PodRunning}}

	for name, obj := range map[string]interface{}{"an error": "not a pod", "success": running} {
		t.Run(name, func(t *testing.T) {
			errs := make(chan error, 1)
			errs <- errors.New("first result")

			done := make(chan struct{})
			go func() {
				defer close(done)
				task.verifyPod(context.Background(), re, utils.NewSyncMap(), 1, obj, errs)
			}()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("verifyPod blocked on a full channel")
			}
			require.EqualError(t, <-errs, "first result", "the first result is kept")
		})
	}
}

// A pod that several expressions match is one pod, not one per expression.
func TestCheckPodsCountsAPodOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v1.PodList{Items: []v1.Pod{
			{ObjectMeta: metav1.ObjectMeta{Name: "job-0"}, Status: v1.PodStatus{Phase: v1.PodRunning}},
		}})
	}))
	defer srv.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)

	task := &CheckPodTask{
		BaseTask:           BaseTask{taskType: TaskCheckPod, taskID: "check"},
		checkPodTaskParams: checkPodTaskParams{Status: string(v1.PodRunning)},
		client:             client,
	}
	info := &ObjInfo{Namespace: "default", PodCount: 1, PodRegexp: []string{`^job-`, `-0$`}}
	require.NoError(t, task.checkPods(context.Background(), info))
}

// Without 'status' the task checks node labels only: a pod counts once it has a node,
// whatever its phase.
func TestCheckPodWithNodeLabelsOnly(t *testing.T) {
	pods := []v1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "job-0"}, Spec: v1.PodSpec{NodeName: "n1"}, Status: v1.PodStatus{Phase: v1.PodRunning}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/nodes/n1" {
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","labels":{"zone":"a"}}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(v1.PodList{Items: pods})
	}))
	defer srv.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)

	newTask := func(zone string) *CheckPodTask {
		task := &CheckPodTask{BaseTask: BaseTask{taskType: TaskCheckPod, taskID: "check"}, client: client}
		require.NoError(t, task.validate(map[string]interface{}{"refTaskId": "job", "nodeLabels": map[string]string{"zone": zone}}))
		return task
	}
	info := &ObjInfo{Namespace: "default", PodCount: 1, PodRegexp: []string{`^job-`}}
	re := []*regexp.Regexp{regexp.MustCompile(`^job-`)}

	require.NoError(t, newTask("a").checkPods(context.Background(), info))
	require.EqualError(t, newTask("b").checkPods(context.Background(), info),
		"CheckPod/check: pod 'job-0' was scheduled on node 'n1' without label 'zone=b'")

	errs := make(chan error, 1)
	newTask("a").verifyPod(context.Background(), re, utils.NewSyncMap(), 1, &pods[0], errs)
	require.Len(t, errs, 1)
	require.NoError(t, <-errs)

	// A pod that has no node yet is not checked: the watch waits for it, the single check fails.
	pods[0].Spec.NodeName = ""
	podMap := utils.NewSyncMap()
	newTask("a").verifyPod(context.Background(), re, podMap, 1, &pods[0], errs)
	require.Empty(t, errs)
	require.Zero(t, podMap.Size())
	require.EqualError(t, newTask("a").checkPods(context.Background(), info), "CheckPod/check: pod job-0 has no node")
}
