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

package results

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	log "k8s.io/klog/v2"
)

func gpuPod(name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(name),
			CreationTimestamp: metav1.NewTime(time.Now().Add(time.Hour))},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{gpuResource: resource.MustParse("8")}}}}},
	}
}

func TestFinishStopsWhenStalled(t *testing.T) {
	old := pollInterval
	pollInterval = 20 * time.Millisecond
	defer func() { pollInterval = old }()

	client := fake.NewSimpleClientset()
	rec, err := Start(context.Background(), client, HarnessOptions{})
	require.NoError(t, err)
	// A gang pod that no scheduler ever places.
	_, err = client.CoreV1().Pods("default").Create(context.Background(), gpuPod("g-0"), metav1.CreateOptions{})
	require.NoError(t, err)
	jobs := []Job{{Name: "default/g", Namespace: "default", Submitted: time.Now(), Pods: 1, PodRegexp: "g-[0-9]+"}}

	dir := t.TempDir()
	logs := captureLog(t)
	start := time.Now()
	err = rec.Finish(context.Background(), dir, time.Minute, jobs, 1, 300*time.Millisecond, DefaultBSLDFloor)

	require.EqualError(t, err, "run stalled: 0/1 jobs started")
	require.Less(t, time.Since(start), 10*time.Second)
	// A stall is an outcome of the run, not a failed operation: it logs at info.
	log.Flush()
	require.Regexp(t, `(?m)^I.*"Results: no pod was placed or finished for too long; stopping the run and recording pods as they are" stall="300ms"$`, logs.String())
	data, err := os.ReadFile(filepath.Join(dir, "results.json")) // #nosec G304 -- results.json the recorder wrote under t.TempDir()
	require.NoError(t, err)
	var s Summary
	require.NoError(t, json.Unmarshal(data, &s))
	require.True(t, s.Stalled)
	require.Equal(t, 1, s.PodsUnscheduled)
}

// A run that does not drain in time is an outcome of the run, not a failed operation: it logs at info.
func TestFinishLogsDrainTimeout(t *testing.T) {
	old := pollInterval
	pollInterval = 20 * time.Millisecond
	defer func() { pollInterval = old }()

	client := fake.NewSimpleClientset()
	rec, err := Start(context.Background(), client, HarnessOptions{})
	require.NoError(t, err)
	// A gang pod that no scheduler ever places.
	_, err = client.CoreV1().Pods("default").Create(context.Background(), gpuPod("g-0"), metav1.CreateOptions{})
	require.NoError(t, err)
	jobs := []Job{{Name: "default/g", Namespace: "default", Submitted: time.Now(), Pods: 1, PodRegexp: "g-[0-9]+"}}

	logs := captureLog(t)
	err = rec.Finish(context.Background(), t.TempDir(), 200*time.Millisecond, jobs, 1, 0, DefaultBSLDFloor)

	require.EqualError(t, err, "run did not drain: 0/1 jobs started")
	log.Flush()
	require.Regexp(t, `(?m)^I.*"Results: run did not drain in time; recording pods as they are" timeout="200ms"$`, logs.String())
}

func TestFinishReportsFragmentation(t *testing.T) {
	old := pollInterval
	pollInterval = 20 * time.Millisecond
	defer func() { pollInterval = old }()

	gpuNode := func(name string) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"example.com/rack": "a"}},
			Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{gpuResource: resource.MustParse("8")}}}
	}
	client := fake.NewSimpleClientset(gpuNode("n0"), gpuNode("n1"), &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cpu"}})
	rec, err := Start(context.Background(), client, HarnessOptions{})
	require.NoError(t, err)
	rec.SetRackLabel("example.com/rack")
	// A pod holds half of n0 until the run ends; n1 stays empty.
	now := metav1.Now()
	pod := gpuPod("p-0")
	pod.CreationTimestamp = now
	pod.Spec.Containers[0].Resources.Requests[gpuResource] = resource.MustParse("4")
	pod.Spec.NodeName = "n0"
	pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: now}}}
	_, err = client.CoreV1().Pods("default").Create(context.Background(), pod, metav1.CreateOptions{})
	require.NoError(t, err)
	jobs := []Job{{Name: "default/p", Namespace: "default", Submitted: now.Time, Pods: 1, PodRegexp: "p-[0-9]+"}}

	dir := t.TempDir()
	require.EqualError(t, rec.Finish(context.Background(), dir, 200*time.Millisecond, jobs, 1, 0, DefaultBSLDFloor),
		"run did not drain: 1/1 jobs started")
	data, err := os.ReadFile(filepath.Join(dir, "results.json")) // #nosec G304 -- results.json the recorder wrote under t.TempDir()
	require.NoError(t, err)
	var s Summary
	require.NoError(t, json.Unmarshal(data, &s))
	require.Equal(t, 16.0, s.GPUCapacity, "the node without GPUs adds nothing")
	require.NotNil(t, s.GPUFragmentation)
	require.InDelta(t, 1.0/3, *s.GPUFragmentation, 1e-9, "4 of the 12 free GPUs sit on a partly used node")
	require.InDelta(t, 1.0, s.FreeNodesMean, 1e-9)
	require.NotNil(t, s.GPUFragmentationRack)
	require.InDelta(t, 1.0, *s.GPUFragmentationRack, 1e-9, "n0 and n1 share a rack that is in use")
}

func TestGPUCapacityRacks(t *testing.T) {
	n0, cpu := gpuNode("n0", "8"), &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cpu"}}
	n0.Labels = map[string]string{"example.com/rack": "a"}
	cpu.Labels = n0.Labels
	client := fake.NewSimpleClientset(n0, gpuNode("n1", "8"), cpu)
	r, err := Start(context.Background(), client, HarnessOptions{})
	require.NoError(t, err)
	r.SetRackLabel("example.com/rack")
	list, err := r.listNodes(context.Background())
	require.NoError(t, err)
	_, racks, _, _ := r.gpuCapacity(list)
	require.Equal(t, map[string]string{"n0": "a"}, racks, "n1 has no label and cpu has no GPUs")

	r.SetRackLabel("")
	_, racks, _, _ = r.gpuCapacity(list)
	require.Empty(t, racks)

	client.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	_, err = r.listNodes(context.Background())
	require.EqualError(t, err, "failed to list nodes: connection refused")
}

func TestFinishWarnsWhenNoNodeHasTheRackLabel(t *testing.T) {
	for _, tc := range []struct {
		name, label, rack string
		warns             bool
	}{
		{name: "no GPU node has the label", label: "example.com/rack", warns: true},
		{name: "a GPU node has the label", label: "example.com/rack", rack: "a"},
		{name: "no label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastPoll(t)
			logs := captureLog(t)
			node := gpuNode("n0", "8")
			if tc.rack != "" {
				node.Labels = map[string]string{"example.com/rack": tc.rack}
			}
			rec, err := Start(context.Background(), fake.NewSimpleClientset(node), HarnessOptions{})
			require.NoError(t, err)
			rec.SetRackLabel(tc.label)
			require.NoError(t, rec.Finish(context.Background(), t.TempDir(), time.Minute, nil, 1, 0, DefaultBSLDFloor))
			if tc.warns {
				require.Contains(t, logs.String(), `"Results: no GPU node has the label" label="example.com/rack"`)
			} else {
				require.NotContains(t, logs.String(), "no GPU node has the label")
			}
		})
	}
}

func TestProgress(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.Equal(t, 0, progress([]Pod{{Created: t0}}))
	require.Equal(t, 1, progress([]Pod{{Created: t0, Scheduled: t0}}))
	require.Equal(t, 3, progress([]Pod{{Scheduled: t0, Finished: t0}, {Scheduled: t0}}))
}

func TestObserveRecordsPriority(t *testing.T) {
	r := &Recorder{pods: map[types.UID]*Pod{}, events: map[types.UID]*Event{}}
	high, plain := gpuPod("high-0"), gpuPod("plain-0")
	prio := int32(1000)
	high.Spec.Priority = &prio

	r.observe(high, false)
	r.observe(plain, false)

	byName := map[string]int{}
	for _, p := range r.snapshot() {
		byName[p.Name] = p.Priority
	}
	require.Equal(t, map[string]int{"high-0": 1000, "plain-0": 0}, byName, "a pod without a priority reads 0")
}

func TestObserveFallbacksReadTheAPIServerClock(t *testing.T) {
	r := &Recorder{pods: map[types.UID]*Pod{}, events: map[types.UID]*Event{}, offset: -1000 * time.Second}
	// Placed and finished with neither a PodScheduled condition nor a terminated state, and deleted.
	done := gpuPod("a-0")
	done.Spec.NodeName = "n1"
	done.Status.Phase = corev1.PodSucceeded
	r.observe(done, false)
	r.observe(gpuPod("b-0"), true)

	want := time.Now().Add(-1000 * time.Second)
	byName := map[string]Pod{}
	for _, p := range r.snapshot() {
		byName[p.Name] = p
	}
	require.WithinDuration(t, want, byName["a-0"].Scheduled, time.Second)
	require.WithinDuration(t, want, byName["a-0"].Finished, time.Second)
	require.WithinDuration(t, want, byName["b-0"].Finished, time.Second)
}

func TestObserveFailedVictimIsEvicted(t *testing.T) {
	r := &Recorder{pods: map[types.UID]*Pod{}, events: map[types.UID]*Event{}}
	jobs := []Job{{Name: "default/a", Namespace: "default", Pods: 1, PodRegexp: "a-[a-z0-9]+"}}

	victim := gpuPod("a-x1")
	victim.Spec.NodeName = "n1"
	victim.Status.Phase = corev1.PodRunning
	r.observe(victim, false)

	// A real kubelet turns the preempted pod Failed before the API server removes it.
	failed := victim.DeepCopy()
	failed.Status.Phase = corev1.PodFailed
	now := metav1.Now()
	failed.DeletionTimestamp = &now
	failed.Status.Conditions = append(failed.Status.Conditions, corev1.PodCondition{
		Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "PreemptionByScheduler"})
	r.observe(failed, false)
	r.observe(failed, true)

	require.False(t, idle(r.snapshot(), jobs), "the job waits for the victim's replacement")
	s := Summarize(r.snapshot(), jobs, 8, time.Now().Add(2*time.Hour), Options{})
	require.Equal(t, 1, s.PodsEvicted)
	require.Zero(t, s.PodsFailed)

	// A pod that fails on its own is still a failure.
	crashed := gpuPod("a-x2")
	crashed.Spec.NodeName = "n1"
	crashed.Status.Phase = corev1.PodFailed
	r.observe(crashed, false)
	require.Equal(t, 1, Summarize(r.snapshot(), jobs, 8, time.Now().Add(2*time.Hour), Options{}).PodsFailed)
}

func TestPodGPUsCountsDRARequests(t *testing.T) {
	pod := gpuPod("p-0")
	pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: "dra", Resources: corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			draGPUResource: resource.MustParse("2"),
			"deviceclass.resource.kubernetes.io/dranet-rdma": resource.MustParse("1"),
		}}})
	require.Equal(t, 10.0, podGPUs(pod))
}

func TestReportEveryWritesPartialFiles(t *testing.T) {
	client := fake.NewSimpleClientset()
	rec, err := Start(context.Background(), client, HarnessOptions{})
	require.NoError(t, err)
	defer rec.halt()

	dir := t.TempDir()
	rec.ReportEvery(context.Background(), dir, 50*time.Millisecond, func() []Job { return nil }, 1)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "partial-002.json"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
}

// A partial report that cannot be written is logged as an error, with the report number.
func TestReportEveryLogsAFailedReportAsAnError(t *testing.T) {
	logs := captureLog(t)
	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{})
	require.NoError(t, err)
	defer rec.halt()

	// A regular file where the directory should be makes every write fail.
	blocker := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	rec.ReportEvery(context.Background(), filepath.Join(blocker, "partial"), 50*time.Millisecond, func() []Job { return nil }, 1)

	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "partial report")
	}, 5*time.Second, 20*time.Millisecond)
	require.Regexp(t, `(?m)^E.*"Results: partial report failed" err=".*not a directory" report=1$`, logs.String())
}

func TestAbortStopsPartialReports(t *testing.T) {
	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{})
	require.NoError(t, err)

	dir := t.TempDir()
	rec.ReportEvery(context.Background(), dir, 50*time.Millisecond, func() []Job { return nil }, 1)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "partial-001.json"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)

	rec.Abort()
	rec.Abort()                        // Abort after Abort, or after Finish, must not close the channel twice.
	time.Sleep(100 * time.Millisecond) // a report already under way may still land
	before, _ := filepath.Glob(filepath.Join(dir, "partial-*.json"))
	time.Sleep(300 * time.Millisecond)
	after, _ := filepath.Glob(filepath.Join(dir, "partial-*.json"))
	require.Equal(t, before, after, "no partial reports after Abort")
}

func TestPartialHonorsBSLDFloor(t *testing.T) {
	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{})
	require.NoError(t, err)
	defer rec.halt()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	jobs := []Job{{Name: "default/a", Namespace: "default", Submitted: t0, Pods: 1, PodRegexp: "a-[0-9]+"}}
	pods := []Pod{{Namespace: "default", Name: "a-0", GPUs: 1, Created: t0, Scheduled: t0.Add(50 * time.Second), Finished: t0.Add(110 * time.Second)}}

	s, err := rec.partial(context.Background(), pods, jobs, 1)
	require.NoError(t, err)
	require.InDelta(t, 1.0, *s.BSLDMacro, 1e-9, "the default 10 minute floor clamps a 60s run")

	rec.SetBSLDFloor(time.Second)
	s, err = rec.partial(context.Background(), pods, jobs, 1)
	require.NoError(t, err)
	require.InDelta(t, 110.0/60, *s.BSLDMacro, 1e-9)
}

// An interim summary counts the preemption events so far, as the final one does.
func TestPartialCountsPreemptionEvents(t *testing.T) {
	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{})
	require.NoError(t, err)
	defer rec.halt()

	rec.observeEvent(&corev1.Event{ObjectMeta: metav1.ObjectMeta{UID: "e"}, Reason: "Preempted",
		LastTimestamp: metav1.NewTime(rec.start.Add(time.Second)), Count: 1})
	s, err := rec.partial(context.Background(), nil, nil, 1)
	require.NoError(t, err)
	require.Equal(t, 1, s.PreemptionEvents)
}
