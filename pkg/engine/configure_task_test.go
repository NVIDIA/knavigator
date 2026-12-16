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
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/NVIDIA/knavigator/pkg/config"
)

func TestNewConfigureTask(t *testing.T) {
	taskID := "configure"
	var priority90 int32 = 90
	testCases := []struct {
		name       string
		simClients bool
		params     map[string]interface{}
		err        string
		task       *ConfigureTask
	}{
		{
			name:       "Case 1: no k8s client",
			simClients: false,
			params:     nil,
			err:        "Configure/configure: Kubernetes client is not set",
		},
		{
			name:       "Case 2: No parameters map",
			simClients: true,
			params:     nil,
			err:        "Configure/configure: missing parameter 'timeout'",
		},
		{
			name:       "Case 3: Invalid timeout value",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "BAD",
			},
			err: "Configure/configure: failed to parse parameters: yaml: unmarshal errors:\n  line 1: cannot unmarshal !!str `BAD` into time.Duration",
		},
		{
			name:       "Case 4: Invalid nodes type",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes":   "BAD",
			},
			err: "Configure/configure: failed to parse parameters: yaml: unmarshal errors:\n  line 1: cannot unmarshal !!str `BAD` into []engine.virtualNode",
		},
		{
			name:       "Case 4b: Resource slice without devices",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes": []interface{}{map[string]interface{}{
					"type": "dgx8", "count": 1,
					"resourceSlices": []interface{}{map[string]interface{}{"driver": "gpu.nvidia.com"}},
				}},
			},
			err: "Configure/configure: resource slice for node type dgx8 must have a driver and positive devices",
		},
		{
			name:       "Case 4b1: Node type that is not a DNS name",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes":   []interface{}{map[string]interface{}{"type": "dgx8\nkind: Node", "count": 1}},
			},
			err: "Configure/configure: invalid node type \"dgx8\\nkind: Node\": must be a DNS-1123 subdomain",
		},
		{
			name:       "Case 4b2: Label key that is not a qualified name",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes": []interface{}{map[string]interface{}{
					"type": "dgx8", "count": 1, "labels": map[string]interface{}{"a: b\nkind: Node": "x"},
				}},
			},
			err: "Configure/configure: invalid label or annotation key \"a: b\\nkind: Node\" for node type dgx8",
		},
		{
			name:       "Case 4c: More racks than nodes",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes":   []interface{}{map[string]interface{}{"type": "dgx8", "count": 2, "racks": 3}},
			},
			err: "Configure/configure: racks for node type dgx8 must be between 0 and count",
		},
		{
			name:       "Case 4d: GPUs without a count",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes": []interface{}{map[string]interface{}{"type": "dgx8", "count": 2,
					"gpus": map[string]interface{}{"product": "H100"}}},
			},
			err: "Configure/configure: gpus for node type dgx8 must have a positive count",
		},
		{
			name:       "Case 4d2: CPUs without sockets",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes": []interface{}{map[string]interface{}{"type": "dgx8", "count": 2,
					"cpus": map[string]interface{}{"coresPerSocket": 48}}},
			},
			err: "Configure/configure: cpus for node type dgx8 must have positive sockets and coresPerSocket",
		},
		{
			name:       "Case 4e: Invalid address",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes":   []interface{}{map[string]interface{}{"type": "dgx8", "count": 2, "address": "10.0.0"}},
			},
			err: "Configure/configure: address for node type dgx8 must be an IP address",
		},
		{
			name:       "Case 5a: Invalid namespace op",
			simClients: true,
			params: map[string]interface{}{
				"timeout":    "1m",
				"namespaces": []interface{}{map[string]interface{}{"name": "ns", "op": "BAD"}},
			},
			err: "Configure/configure: invalid namespace operation BAD; supported: create, delete",
		},
		{
			name:       "Case 5b: Invalid configmap op",
			simClients: true,
			params: map[string]interface{}{
				"timeout":    "1m",
				"configmaps": []interface{}{map[string]interface{}{"name": "ns", "op": "BAD"}},
			},
			err: "Configure/configure: invalid configmap operation BAD; supported: create, delete",
		},
		{
			name:       "Case 6a: Invalid priority class op",
			simClients: true,
			params: map[string]interface{}{
				"timeout":         "1m",
				"namespaces":      []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"priorityClasses": []interface{}{map[string]interface{}{"name": "high-priority", "op": "BAD"}},
			},
			err: "Configure/configure: invalid PriorityClass operation BAD; supported: create, delete",
		},
		{
			name:       "Case 6b: Missing PriorityClass value",
			simClients: true,
			params: map[string]interface{}{
				"timeout":         "1m",
				"namespaces":      []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"priorityClasses": []interface{}{map[string]interface{}{"name": "high-priority", "op": "create"}},
			},
			err: "Configure/configure: must provide value when creating PriorityClass",
		},
		{
			name:       "Case 7a: Missing deployment namespace",
			simClients: true,
			params: map[string]interface{}{
				"timeout":            "1m",
				"namespaces":         []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"deploymentRestarts": []interface{}{map[string]interface{}{"name": "deploy"}},
			},
			err: "Configure/configure: must provide namespace when restarting deployment",
		},
		{
			name:       "Case 7b: Missing deployment name and labels",
			simClients: true,
			params: map[string]interface{}{
				"timeout":            "1m",
				"namespaces":         []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"deploymentRestarts": []interface{}{map[string]interface{}{"namespace": "name"}},
			},
			err: "Configure/configure: must provide either name or labels when restarting deployment",
		},
		{
			name:       "Case 7b1: Pod kill without labels",
			simClients: true,
			params: map[string]interface{}{
				"timeout":  "1m",
				"podKills": []interface{}{map[string]interface{}{"namespace": "sched"}},
			},
			err: "Configure/configure: must provide namespace and labels when killing pods",
		},
		{
			name:       "Case 7c: Both deployment name and labels are present",
			simClients: true,
			params: map[string]interface{}{
				"timeout":    "1m",
				"namespaces": []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"deploymentRestarts": []interface{}{map[string]interface{}{
					"namespace": "name",
					"name":      "deploy",
					"labels":    map[string]interface{}{"key": "value"},
				}},
			},
			err: "Configure/configure: must provide either name or labels when restarting deployment",
		},
		{
			name:       "Case 7d: Missing deployment label",
			simClients: true,
			params: map[string]interface{}{
				"timeout":    "1m",
				"namespaces": []interface{}{map[string]interface{}{"name": "ns", "op": "create"}},
				"deploymentRestarts": []interface{}{map[string]interface{}{
					"namespace": "name",
					"labels":    map[string]interface{}{"": "value"},
				}},
			},
			err: "Configure/configure: must provide non-empty label name when restarting deployment",
		},
		{
			name:       "Case 8: Valid parameters with default",
			simClients: true,
			params:     map[string]interface{}{"timeout": "1m"},
			task: &ConfigureTask{
				BaseTask: BaseTask{
					taskType: TaskConfigure,
					taskID:   taskID,
				},
				configureTaskParams: configureTaskParams{
					Timeout: time.Duration(time.Minute),
				},
				client: testK8sClient,
			},
		},
		{
			name:       "Case 9: Valid parameters without default",
			simClients: true,
			params: map[string]interface{}{
				"timeout": "1m",
				"nodes": []interface{}{
					map[string]interface{}{"type": "dgxa100.40g", "count": 2},
					map[string]interface{}{"type": "cpu-tiny", "count": 4, "address": "10.0.0.1"},
				},
				"namespaces": []interface{}{
					map[string]interface{}{"name": "ns1", "op": "create"},
					map[string]interface{}{"name": "ns2", "op": "delete"},
				},
				"configmaps": []interface{}{
					map[string]interface{}{
						"name":      "cm1",
						"namespace": "default",
						"op":        "create",
						"data":      map[string]string{"key": "value"},
					},
				},
				"priorityClasses": []interface{}{
					map[string]interface{}{"name": "high-priority", "op": "create", "value": 90},
					map[string]interface{}{"name": "low-priority", "op": "delete"},
				},
				"deploymentRestarts": []interface{}{
					map[string]interface{}{"namespace": "ns1", "name": "deploy1"},
					map[string]interface{}{"namespace": "ns2", "labels": map[string]interface{}{"key": "value"}},
				},
			},
			task: &ConfigureTask{
				BaseTask: BaseTask{
					taskType: TaskConfigure,
					taskID:   taskID,
				},
				configureTaskParams: configureTaskParams{
					Timeout: time.Duration(time.Minute),
					Nodes: []virtualNode{
						{
							Type:  "dgxa100.40g",
							Count: 2,
						},
						{
							Type:    "cpu-tiny",
							Count:   4,
							Address: "10.0.0.1",
						},
					},
					Namespaces: []namespace{
						{
							Name: "ns1",
							Op:   OpCreate,
						},
						{
							Name: "ns2",
							Op:   OpDelete,
						},
					},
					ConfigMaps: []configmap{
						{
							Name:      "cm1",
							Namespace: "default",
							Op:        OpCreate,
							Data:      map[string]string{"key": "value"},
						},
					},
					PriorityClasses: []priorityClass{
						{
							Name:  "high-priority",
							Value: &priority90,
							Op:    OpCreate,
						},
						{
							Name: "low-priority",
							Op:   OpDelete,
						},
					},
					DeploymentRestarts: []*deploymentRestart{
						{
							Namespace: "ns1",
							Name:      "deploy1",
						},
						{
							Namespace: "ns2",
							Labels:    map[string]string{"key": "value"},
						},
					},
				},
				client: testK8sClient,
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			eng, err := New(nil, nil, tc.simClients)
			require.NoError(t, err)

			task, err := eng.GetTask(&config.Task{
				ID:     taskID,
				Type:   TaskConfigure,
				Params: tc.params,
			})
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				require.Nil(t, tc.task)
			} else {
				require.NoError(t, err)
				require.NotNil(t, tc.task)
				require.Equal(t, tc.task, task)
			}
		})
	}
}

func TestNodes2JSON(t *testing.T) {
	testCases := []struct {
		name  string
		nodes []virtualNode
		expr  string
	}{
		{
			name:  "Case 1: single entry",
			nodes: []virtualNode{{Type: "dgxa100.40g", Count: 2}},
			expr:  `{"nodes":[{"type":"dgxa100.40g","count":2}]}`,
		},
		{
			name:  "Case 2: multiple entries",
			nodes: []virtualNode{{Type: "dgxa100.80g", Count: 4}, {Type: "cpu-tiny", Count: 4}},
			expr:  `{"nodes":[{"type":"dgxa100.80g","count":4},{"type":"cpu-tiny","count":4}]}`,
		},
		{
			name: "Case 3: taints and resource slices",
			nodes: []virtualNode{{
				Type:           "dgx8",
				Count:          1,
				Taints:         []corev1.Taint{{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoExecute}},
				ResourceSlices: []resourceSlice{{Driver: "gpu.nvidia.com", Devices: 8}},
			}},
			expr: `{"nodes":[{"type":"dgx8","count":1,"taints":[{"key":"dedicated","value":"gpu","effect":"NoExecute"}],` +
				`"resourceSlices":[{"driver":"gpu.nvidia.com","devices":8}]}]}`,
		},
		{
			name:  "Case 4: racks and gpus",
			nodes: []virtualNode{{Type: "h100", Count: 64, Racks: 8, GPUs: &nodeGPUs{Count: 8, Product: "H100"}}},
			expr:  `{"nodes":[{"type":"h100","count":64,"racks":8,"gpus":{"count":8,"product":"H100"}}]}`,
		},
		{
			name:  "Case 4b: cpus",
			nodes: []virtualNode{{Type: "h100", Count: 2, CPUs: &nodeCPUs{Sockets: 2, CoresPerSocket: 48, SMT: true}}},
			expr:  `{"nodes":[{"type":"h100","count":2,"cpus":{"sockets":2,"coresPerSocket":48,"smt":true}}]}`,
		},
		{
			name:  "Case 4c: gpus without DRA",
			nodes: []virtualNode{{Type: "h100", Count: 2, GPUs: &nodeGPUs{Count: 8, DRA: new(bool)}}},
			expr:  `{"nodes":[{"type":"h100","count":2,"gpus":{"count":8,"dra":false}}]}`,
		},
		{
			name:  "Case 5: address",
			nodes: []virtualNode{{Type: "dgx8", Count: 2, Address: "10.0.0.1"}},
			expr:  `{"nodes":[{"type":"dgx8","count":2,"address":"10.0.0.1"}]}`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := nodes2json(tc.nodes)
			require.NoError(t, err)
			require.Equal(t, tc.expr, out)
		})
	}
}

func TestUpdateVirtualNodesInSteps(t *testing.T) {
	testCases := []struct {
		name    string
		release string
		calls   []string
	}{
		{
			name: "new release",
			calls: []string{
				`{"nodes":[{"type":"a","count":300,"upTo":128},{"type":"b","count":100,"upTo":100}]}`,
				`{"nodes":[{"type":"a","count":300,"upTo":256},{"type":"b","count":100,"upTo":100}]}`,
				`{"nodes":[{"type":"a","count":300,"upTo":300},{"type":"b","count":100,"upTo":100}]}`,
			},
		},
		{
			// Growing an existing release keeps its nodes; a changed type at a position does not.
			name:    "existing release",
			release: `{"nodes":[{"type":"a","count":300,"upTo":256},{"type":"c","count":100}]}`,
			calls: []string{
				`{"nodes":[{"type":"a","count":300,"upTo":256},{"type":"b","count":100,"upTo":100}]}`,
				`{"nodes":[{"type":"a","count":300,"upTo":300},{"type":"b","count":100,"upTo":100}]}`,
			},
		},
		{
			// A release without upTo has random node names, so it is rebuilt in steps too.
			name:    "release without upTo",
			release: `{"nodes":[{"type":"a","count":300},{"type":"b","count":100}]}`,
			calls: []string{
				`{"nodes":[{"type":"a","count":300,"upTo":128},{"type":"b","count":100,"upTo":100}]}`,
				`{"nodes":[{"type":"a","count":300,"upTo":256},{"type":"b","count":100,"upTo":100}]}`,
				`{"nodes":[{"type":"a","count":300,"upTo":300},{"type":"b","count":100,"upTo":100}]}`,
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// A fake helm prints the release's values, or fails without one, and records the
			// values file of each upgrade.
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			values := filepath.Join(dir, "values")
			if tc.release != "" {
				require.NoError(t, os.WriteFile(values, []byte(tc.release), 0o600))
			}
			script := "#!/bin/sh\nif [ \"$1\" = get ]; then exec cat " + values + "; fi\n" +
				"for last; do :; done\ncat \"$last\" >> " + calls + "\necho >> " + calls + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "helm"), []byte(script), 0o755)) // #nosec G306 -- the fake helm on PATH must be executable
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("KNAVIGATOR_VIRTUAL_NODES_CHART", "chart")

			task := &ConfigureTask{configureTaskParams: configureTaskParams{
				Nodes: []virtualNode{{Type: "a", Count: 300}, {Type: "b", Count: 100}},
			}}
			require.NoError(t, task.updateVirtualNodes(context.Background()))

			out, err := os.ReadFile(calls) // #nosec G304 -- a file this test created under t.TempDir()
			require.NoError(t, err)
			require.Equal(t, tc.calls, strings.Split(strings.TrimSpace(string(out)), "\n"))
			require.Zero(t, task.Nodes[0].UpTo, "steps must not change the task's nodes")
		})
	}
}

func TestParseGPUsDRA(t *testing.T) {
	var nodes []virtualNode
	require.NoError(t, yaml.Unmarshal([]byte("- {type: h100, count: 2, gpus: {count: 8, dra: false}}\n- {type: a100, count: 1, gpus: {count: 8}}\n"), &nodes))
	require.NotNil(t, nodes[0].GPUs.DRA)
	require.False(t, *nodes[0].GPUs.DRA)
	require.Nil(t, nodes[1].GPUs.DRA)
}

// The API server does not allow a PriorityClass value to change in an update, so a class that
// exists with another value has to be replaced.
func TestConfigureReplacesPriorityClassWithAnotherValue(t *testing.T) {
	existing := &schedulingv1.PriorityClass{Value: 10}
	existing.Name = "high"
	existing.Labels = map[string]string{managedByLabel: "knavigator"}
	existing.APIVersion, existing.Kind = "scheduling.k8s.io/v1", "PriorityClass"
	var calls []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(existing)
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]string{"kind": "Status", "apiVersion": "v1", "status": "Success"})
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(existing)
		default: // the real API server answers an update of the value with 422
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"kind": "Status", "apiVersion": "v1", "status": "Failure",
				"message": "value: Forbidden: may not be changed in an update.", "reason": "Invalid", "code": 422})
		}
	}))
	defer ts.Close()

	client, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL})
	require.NoError(t, err)
	value := int32(20)
	task := &ConfigureTask{
		BaseTask:            BaseTask{taskType: TaskConfigure, taskID: "configure"},
		configureTaskParams: configureTaskParams{PriorityClasses: []priorityClass{{Name: "high", Value: &value, Op: OpCreate}}},
		client:              client,
	}

	require.NoError(t, task.updatePriorityClasses(context.Background()))
	require.Equal(t, []string{http.MethodGet, http.MethodDelete, http.MethodPost}, calls)
}

// replaceServer serves existing, or 404 when it is nil, for a GET and records the method of every call and the body of
// every POST. The first POST fails with 500 when failFirstCreate is set.
func replaceServer(t *testing.T, existing *schedulingv1.PriorityClass, failFirstCreate bool) (*ConfigureTask, *[]string, *[]schedulingv1.PriorityClass) {
	var calls []string
	var created []schedulingv1.PriorityClass
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			if existing == nil {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "NotFound", "code": 404})
				return
			}
			_ = json.NewEncoder(w).Encode(existing)
		case http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]string{"kind": "Status", "apiVersion": "v1", "status": "Success"})
		case http.MethodPost:
			var pc schedulingv1.PriorityClass
			_ = json.NewDecoder(r.Body).Decode(&pc)
			created = append(created, pc)
			if failFirstCreate && len(created) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": 500})
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(pc)
		}
	}))
	t.Cleanup(ts.Close)

	client, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	require.NoError(t, err)
	value := int32(20)
	task := &ConfigureTask{
		BaseTask:            BaseTask{taskType: TaskConfigure, taskID: "configure"},
		configureTaskParams: configureTaskParams{PriorityClasses: []priorityClass{{Name: "high", Value: &value, Op: OpCreate}}},
		client:              client,
	}
	return task, &calls, &created
}

func existingPriorityClass() *schedulingv1.PriorityClass {
	pc := &schedulingv1.PriorityClass{Value: 10, Description: "team class"}
	pc.Name = "high"
	pc.Labels = map[string]string{"team": "a", managedByLabel: "knavigator"}
	pc.Annotations = map[string]string{"owner": "a"}
	pc.ResourceVersion, pc.UID = "7", "uid-1"
	pc.APIVersion, pc.Kind = "scheduling.k8s.io/v1", "PriorityClass"
	return pc
}

func TestReplacedPriorityClassKeepsItsMetadata(t *testing.T) {
	task, _, created := replaceServer(t, existingPriorityClass(), false)
	require.NoError(t, task.updatePriorityClasses(context.Background()))
	require.Len(t, *created, 1)
	got := (*created)[0]
	require.Equal(t, int32(20), got.Value)
	require.Equal(t, "team class", got.Description)
	require.Equal(t, map[string]string{"team": "a", managedByLabel: "knavigator"}, got.Labels)
	require.Equal(t, map[string]string{"owner": "a"}, got.Annotations)
}

func TestReplacePriorityClassRestoresTheOldOneOnFailure(t *testing.T) {
	task, calls, created := replaceServer(t, existingPriorityClass(), true)
	require.Error(t, task.updatePriorityClasses(context.Background()))
	require.Equal(t, []string{http.MethodGet, http.MethodDelete, http.MethodPost, http.MethodPost}, *calls)
	require.Len(t, *created, 2)
	restored := (*created)[1]
	require.Equal(t, int32(10), restored.Value)
	require.Equal(t, "team class", restored.Description)
	require.Empty(t, restored.ResourceVersion)
	require.Empty(t, restored.UID)
}

func TestReplacedPriorityClassKeepsItsPreemptionPolicy(t *testing.T) {
	existing := existingPriorityClass()
	never := corev1.PreemptNever
	existing.PreemptionPolicy = &never
	task, _, created := replaceServer(t, existing, false)
	require.NoError(t, task.updatePriorityClasses(context.Background()))
	require.Len(t, *created, 1)
	require.Equal(t, &never, (*created)[0].PreemptionPolicy, "only the value was asked to change")
}

func TestReplacePriorityClassRestoresAfterTheContextEnds(t *testing.T) {
	var posts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(existingPriorityClass())
		case http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]string{"kind": "Status", "apiVersion": "v1", "status": "Success"})
		case http.MethodPost:
			if posts.Add(1) == 1 {
				// The replacement hangs until the task's context ends. The server notices the client
				// going away only once it has read the body.
				_, _ = io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.Copy(w, r.Body)
		}
	}))
	defer ts.Close()
	client, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	require.NoError(t, err)
	value := int32(20)
	task := &ConfigureTask{
		BaseTask:            BaseTask{taskType: TaskConfigure, taskID: "configure"},
		configureTaskParams: configureTaskParams{PriorityClasses: []priorityClass{{Name: "high", Value: &value, Op: OpCreate}}},
		client:              client,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	require.Error(t, task.updatePriorityClasses(ctx))
	require.Equal(t, int32(2), posts.Load(), "the old class is put back")
}

func TestReplacePriorityClassRefusesTheGlobalDefault(t *testing.T) {
	existing := existingPriorityClass()
	existing.GlobalDefault = true
	task, calls, _ := replaceServer(t, existing, false)
	require.ErrorContains(t, task.updatePriorityClasses(context.Background()), "global default")
	require.Equal(t, []string{http.MethodGet}, *calls, "nothing is deleted")
}

func TestCreatedPriorityClassIsLabeled(t *testing.T) {
	task, _, created := replaceServer(t, nil, false)
	require.NoError(t, task.updatePriorityClasses(context.Background()))
	require.Len(t, *created, 1)
	require.Equal(t, "knavigator", (*created)[0].Labels[managedByLabel])
}

func TestReplacePriorityClassRefusesAForeignClass(t *testing.T) {
	existing := existingPriorityClass()
	delete(existing.Labels, managedByLabel)
	task, calls, _ := replaceServer(t, existing, false)
	require.ErrorContains(t, task.updatePriorityClasses(context.Background()), "not created by knavigator")
	require.Equal(t, []string{http.MethodGet}, *calls, "nothing is deleted")
}

func TestConfigureTopology(t *testing.T) {
	model := filepath.Join(t.TempDir(), "model.yaml")
	require.NoError(t, os.WriteFile(model, []byte(
		"switches:\n  spine: {switches: [leaf]}\nblocks:\n- switch: leaf\n  nodes: [\"n[1-2]\"]\n"+
			"  annotations: {accelerator.topology.test/domain: nvl1}\n"), 0o600))

	newTask := func(node map[string]interface{}) (*ConfigureTask, error) {
		return newConfigureTask(testK8sClient, &config.Task{ID: "configure", Type: TaskConfigure,
			Params: map[string]interface{}{"nodes": []interface{}{node}, "timeout": "1m"}})
	}

	task, err := newTask(map[string]interface{}{"type": "gb300", "topology": model})
	require.NoError(t, err)
	node := task.Nodes[0]
	require.Equal(t, 2, node.Count)
	require.Equal(t, "n2", node.Hosts[1].Name)
	require.Equal(t, "nvl1", node.Hosts[1].Values["domain"])
	require.Equal(t, "leaf", node.Hosts[1].Labels["fabric.topograph.run/tier-0"])
	require.Equal(t, "1", node.Hosts[1].Labels["topology.knavigator.nvidia.com/domain-node"])

	_, err = newTask(map[string]interface{}{"type": "gb300", "topology": model, "count": 2})
	require.EqualError(t, err, "Configure/configure: node type gb300 takes its nodes from topology, so it cannot set count or racks")

	_, err = newTask(map[string]interface{}{"type": "gb300", "topology": filepath.Join(t.TempDir(), "missing.yaml")})
	require.ErrorContains(t, err, "missing.yaml")
}

// podKillServer lists pods, records each delete request, and serves a deleted pod for `stops`
// more GETs before it answers 404, as a pod does while its containers stop.
func podKillServer(t *testing.T, pods []corev1.Pod, stops int) (*ConfigureTask, *[]string, *[]metav1.DeleteOptions) {
	var calls []string
	var deletes []metav1.DeleteOptions
	gets := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		name := filepath.Base(r.URL.Path)
		switch {
		case r.Method == http.MethodGet && name == "pods":
			require.Equal(t, "app=sched", r.URL.Query().Get("labelSelector"))
			_ = json.NewEncoder(w).Encode(&corev1.PodList{Items: pods})
		case r.Method == http.MethodDelete:
			var opts metav1.DeleteOptions
			_ = json.NewDecoder(r.Body).Decode(&opts)
			deletes = append(deletes, opts)
			_ = json.NewEncoder(w).Encode(map[string]string{"kind": "Status", "apiVersion": "v1", "status": "Success"})
		case r.Method == http.MethodGet:
			if gets[name] < stops {
				gets[name]++
				for i := range pods {
					if pods[i].Name == name {
						_ = json.NewEncoder(w).Encode(&pods[i])
					}
				}
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": "NotFound", "code": 404})
		}
	}))
	t.Cleanup(ts.Close)

	// client-go sends core types as protobuf by default; JSON lets the server read the delete options.
	client, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	require.NoError(t, err)
	task := &ConfigureTask{BaseTask: BaseTask{taskType: TaskConfigure, taskID: "configure"}, client: client}
	return task, &calls, &deletes
}

func TestKillPodsWaitsUntilThePodsAreGone(t *testing.T) {
	pod := corev1.Pod{}
	pod.Name, pod.Namespace, pod.UID = "sched-1", "ns", "uid-1"
	task, calls, deletes := podKillServer(t, []corev1.Pod{pod}, 1)

	err := task.killPods(context.Background(), &podKill{Namespace: "ns", Labels: map[string]string{"app": "sched"}})
	require.NoError(t, err)
	require.Len(t, *deletes, 1)
	require.Equal(t, int64(1), *(*deletes)[0].GracePeriodSeconds)
	require.Equal(t, []string{
		"GET /api/v1/namespaces/ns/pods",
		"DELETE /api/v1/namespaces/ns/pods/sched-1",
		"GET /api/v1/namespaces/ns/pods/sched-1", // still stopping
		"GET /api/v1/namespaces/ns/pods/sched-1", // gone
	}, *calls)
}

func TestKillPodsFailsWithoutAPod(t *testing.T) {
	task, _, deletes := podKillServer(t, nil, 0)

	err := task.killPods(context.Background(), &podKill{Namespace: "ns", Labels: map[string]string{"app": "sched"}})
	require.EqualError(t, err, "no pod with labels app=sched in namespace ns to kill")
	require.Empty(t, *deletes)
}
