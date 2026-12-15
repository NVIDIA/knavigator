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

package metrics

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const testNamespace = "monitored"

// newClient returns a real clientset, the type ReportResourceUsage takes,
// whose API server lists the given pods and nodes. A nil list makes that
// request fail with 403, as missing RBAC permissions do.
func newClient(t *testing.T, pods *corev1.PodList, nodes *corev1.NodeList) *kubernetes.Clientset {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var list any
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/"+testNamespace+"/pods" && pods != nil:
			list = pods
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/nodes" && nodes != nil:
			list = nodes
		default:
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(list); err != nil {
			t.Errorf("encoding the response to %s: %v", r.URL.Path, err)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	require.NoError(t, err)
	return client
}

// quantities builds a resource list from name, quantity pairs.
func quantities(pairs ...string) corev1.ResourceList {
	list := corev1.ResourceList{}
	for i := 0; i+1 < len(pairs); i += 2 {
		list[corev1.ResourceName(pairs[i])] = resource.MustParse(pairs[i+1])
	}
	return list
}

func newPod(name, node string, phase corev1.PodPhase, containers ...corev1.ResourceRequirements) corev1.Pod {
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
		Spec:       corev1.PodSpec{NodeName: node},
		Status:     corev1.PodStatus{Phase: phase},
	}
	for i, res := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{
			Name:      fmt.Sprintf("c%d", i),
			Resources: res,
		})
	}
	return pod
}

func newNode(name string, labels map[string]string, allocatable corev1.ResourceList) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Status:     corev1.NodeStatus{Allocatable: allocatable},
	}
}

func testPods() *corev1.PodList {
	return &corev1.PodList{
		TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"},
		Items: []corev1.Pod{
			// Requests and limits add up over the containers of a pod.
			newPod("a", "node-1", corev1.PodRunning,
				corev1.ResourceRequirements{
					Requests: quantities("cpu", "500m", "memory", "1Gi"),
					Limits:   quantities("cpu", "1", "memory", "2Gi"),
				},
				corev1.ResourceRequirements{
					Requests: quantities("cpu", "250m", "nvidia.com/gpu", "2"),
					Limits:   quantities("nvidia.com/gpu", "2"),
				}),
			// A pod that is not running does not count.
			newPod("b", "node-1", corev1.PodPending, corev1.ResourceRequirements{
				Requests: quantities("cpu", "4", "nvidia.com/gpu", "4"),
				Limits:   quantities("cpu", "4", "nvidia.com/gpu", "4"),
			}),
			newPod("c", "node-2", corev1.PodRunning, corev1.ResourceRequirements{
				Requests: quantities("cpu", "1"),
			}),
		},
	}
}

func testNodes() *corev1.NodeList {
	return &corev1.NodeList{
		TypeMeta: metav1.TypeMeta{Kind: "NodeList", APIVersion: "v1"},
		Items: []corev1.Node{
			newNode("node-1", map[string]string{"zone": "a"},
				quantities("cpu", "4", "memory", "16Gi", "nvidia.com/gpu", "8")),
			newNode("node-2", map[string]string{"zone": "b"}, quantities("cpu", "2")),
			// No running pods, no zone label and no allocatable CPU.
			newNode("node-3", nil, quantities("cpu", "0")),
		},
	}
}

func TestReportResourceUsage(t *testing.T) {
	setupGauges(t)

	client := newClient(t, testPods(), testNodes())
	ReportResourceUsage(t.Context(), client, testNamespace, []string{"cpu", "nvidia.com/gpu"}, []string{"zone"})

	// Every node gets a series per listed resource, 0 when nothing running
	// on it requests or limits that resource. Memory is not listed.
	require.InDeltaMapValues(t, map[string]float64{
		"node=node-1,resource=cpu,zone=a":            0.75,
		"node=node-1,resource=nvidia.com/gpu,zone=a": 2,
		"node=node-2,resource=cpu,zone=b":            1,
		"node=node-2,resource=nvidia.com/gpu,zone=b": 0,
		"node=node-3,resource=cpu,zone=":             0,
		"node=node-3,resource=nvidia.com/gpu,zone=":  0,
	}, series(t, "node_resource_requests"), 1e-9)

	require.InDeltaMapValues(t, map[string]float64{
		"node=node-1,resource=cpu,zone=a":            1,
		"node=node-1,resource=nvidia.com/gpu,zone=a": 2,
		"node=node-2,resource=cpu,zone=b":            0,
		"node=node-2,resource=nvidia.com/gpu,zone=b": 0,
		"node=node-3,resource=cpu,zone=":             0,
		"node=node-3,resource=nvidia.com/gpu,zone=":  0,
	}, series(t, "node_resource_limits"), 1e-9)

	// Occupancy is requests over allocatable in percent, only for resources
	// the node has a nonzero allocatable amount of.
	require.InDeltaMapValues(t, map[string]float64{
		"node=node-1,resource=cpu,zone=a":            18.75,
		"node=node-1,resource=nvidia.com/gpu,zone=a": 25,
		"node=node-2,resource=cpu,zone=b":            50,
	}, series(t, "node_resource_occupancy"), 1e-9)
}

// TestReportResourceUsageListErrors uses the lists TestReportResourceUsage
// reports on, so the only difference is the failing request.
func TestReportResourceUsageListErrors(t *testing.T) {
	testCases := []struct {
		name  string
		pods  *corev1.PodList
		nodes *corev1.NodeList
	}{
		{
			name:  "pods cannot be listed",
			nodes: testNodes(),
		},
		{
			name: "nodes cannot be listed",
			pods: testPods(),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			setupGauges(t)

			client := newClient(t, tc.pods, tc.nodes)
			ReportResourceUsage(t.Context(), client, testNamespace, []string{"cpu"}, []string{"zone"})

			for _, name := range []string{"node_resource_requests", "node_resource_limits", "node_resource_occupancy"} {
				require.Empty(t, series(t, name), "%s has series after a failed list", name)
			}
		})
	}
}

// TestReportResourceUsageDropsDeletedNodes checks that the series of a node
// that is gone from the cluster do not stay at their last value.
func TestReportResourceUsageDropsDeletedNodes(t *testing.T) {
	setupGauges(t)

	resources := []string{"cpu"}
	ReportResourceUsage(t.Context(), newClient(t, testPods(), testNodes()), testNamespace, resources, []string{"zone"})
	require.Contains(t, series(t, "node_resource_requests"), "node=node-2,resource=cpu,zone=b")

	nodes := testNodes()
	nodes.Items = nodes.Items[:1]
	ReportResourceUsage(t.Context(), newClient(t, testPods(), nodes), testNamespace, resources, []string{"zone"})

	for _, name := range []string{"node_resource_requests", "node_resource_limits", "node_resource_occupancy"} {
		for key := range series(t, name) {
			require.Contains(t, key, "node=node-1", "%s kept a series of a deleted node", name)
		}
	}
}

// TestReportResourceUsageDropsOccupancyWithoutAllocatable checks that the occupancy of a node whose
// allocatable amount drops to zero or goes away, as when its GPUs fail, does not stay at its last value.
func TestReportResourceUsageDropsOccupancyWithoutAllocatable(t *testing.T) {
	setupGauges(t)

	resources := []string{"nvidia.com/gpu"}
	for name, drop := range map[string]func(corev1.ResourceList){
		"zero":    func(l corev1.ResourceList) { l["nvidia.com/gpu"] = resource.MustParse("0") },
		"missing": func(l corev1.ResourceList) { delete(l, "nvidia.com/gpu") },
	} {
		ReportResourceUsage(t.Context(), newClient(t, testPods(), testNodes()), testNamespace, resources, []string{"zone"})
		require.Contains(t, series(t, "node_resource_occupancy"), "node=node-1,resource=nvidia.com/gpu,zone=a", name)

		nodes := testNodes()
		drop(nodes.Items[0].Status.Allocatable)
		ReportResourceUsage(t.Context(), newClient(t, testPods(), nodes), testNamespace, resources, []string{"zone"})

		require.NotContains(t, series(t, "node_resource_occupancy"), "node=node-1,resource=nvidia.com/gpu,zone=a", name)
		require.Contains(t, series(t, "node_resource_requests"), "node=node-1,resource=nvidia.com/gpu,zone=a", name)
	}
}
