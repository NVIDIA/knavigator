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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/eventlog"
)

// The pod and Job cases below port the Suite's pkg/recorder/recorder_test.go at e5968b1, so both
// tools write the same transitions.

// t0 is after the start of every run in these tests, as the event log leaves out objects created before.
var t0 = time.Now().Add(time.Hour).Truncate(time.Second).UTC()

func at(s int) metav1.Time { return metav1.NewTime(t0.Add(time.Duration(s) * time.Second)) }

func suitePod() *corev1.Pod {
	prio := int32(1000)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p0", Namespace: "scs-gang", UID: "uid-p0", CreationTimestamp: at(0),
			Labels: map[string]string{eventlog.ProbeLabel: "gang", eventlog.JobLabel: "gang-a", eventlog.TenantLabel: "t1"}},
		Spec: corev1.PodSpec{Priority: &prio, Containers: []corev1.Container{{Name: "main",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{gpuResource: resource.MustParse("8")}}}}},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
}

func boundPod(p *corev1.Pod) *corev1.Pod {
	q := p.DeepCopy()
	q.Spec.NodeName = "n2"
	q.Status.Conditions = append(q.Status.Conditions, corev1.PodCondition{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: at(1)})
	return q
}

func startedPod(p *corev1.Pod) *corev1.Pod {
	q := p.DeepCopy()
	q.Status.Phase = corev1.PodRunning
	q.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "main", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: at(2)}}}}
	return q
}

func succeededPod(p *corev1.Pod) *corev1.Pod {
	q := p.DeepCopy()
	q.Status.Phase = corev1.PodSucceeded
	q.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "main", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{FinishedAt: at(22), StartedAt: at(22)}}}}
	return q
}

func suiteJob() *batchv1.Job {
	three := int32(3)
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "gang-a", Namespace: "scs-gang-t1", UID: "uid-gang-a", CreationTimestamp: at(0),
			Labels: map[string]string{eventlog.ProbeLabel: "gang", eventlog.TenantLabel: "t1"}},
		Spec: batchv1.JobSpec{Parallelism: &three, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{gpuResource: resource.MustParse("8")}}}}}}},
	}
}

func transitionsOf(cs []change) []eventlog.Transition {
	out := []eventlog.Transition{}
	for _, c := range cs {
		out = append(out, c.transition)
	}
	return out
}

func TestPodChanges(t *testing.T) {
	cs := podChanges(nil, suitePod())
	require.Equal(t, []eventlog.Transition{eventlog.Created}, transitionsOf(cs))
	require.Equal(t, t0, *cs[0].apiTime, "the creation timestamp")
	require.Equal(t, "s", cs[0].precision)

	cs = podChanges(suitePod(), boundPod(suitePod()))
	require.Equal(t, []eventlog.Transition{eventlog.Scheduled}, transitionsOf(cs))
	require.Equal(t, "n2", cs[0].node)
	require.Equal(t, t0.Add(time.Second), *cs[0].apiTime, "the PodScheduled time")

	cs = podChanges(boundPod(suitePod()), startedPod(boundPod(suitePod())))
	require.Equal(t, []eventlog.Transition{eventlog.Running}, transitionsOf(cs))
	require.Equal(t, t0.Add(2*time.Second), *cs[0].apiTime, "the container's start")

	cs = podChanges(startedPod(boundPod(suitePod())), succeededPod(startedPod(boundPod(suitePod()))))
	require.Equal(t, []eventlog.Transition{eventlog.Succeeded}, transitionsOf(cs))
	require.Equal(t, t0.Add(22*time.Second), *cs[0].apiTime, "the container's finish")

	require.Equal(t, []eventlog.Transition{eventlog.Created, eventlog.Scheduled, eventlog.Running},
		transitionsOf(podChanges(nil, startedPod(boundPod(suitePod())))), "a pod first seen running gives every transition it passed")

	p := startedPod(boundPod(suitePod()))
	require.Empty(t, podChanges(p, p.DeepCopy()), "an update that changes no tracked field")
}

func TestPodChangesFailedWithoutTime(t *testing.T) {
	p := boundPod(suitePod())
	failed := p.DeepCopy()
	failed.Status.Phase = corev1.PodFailed
	failed.Status.Reason = "DeadlineExceeded"

	cs := podChanges(p, failed)

	require.Equal(t, []eventlog.Transition{eventlog.Failed}, transitionsOf(cs))
	require.Equal(t, "DeadlineExceeded", cs[0].reason)
	require.Nil(t, cs[0].apiTime, "no container finished")
	require.Empty(t, cs[0].precision, "no precision without a time")
}

func TestPodChangesPreemptedOrEvicted(t *testing.T) {
	p := startedPod(boundPod(suitePod()))
	disrupted := func(reason string) *corev1.Pod {
		q := p.DeepCopy()
		q.Status.Conditions = append(q.Status.Conditions, corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue,
			Reason: reason, Message: "removed", LastTransitionTime: at(10)})
		return q
	}

	cs := podChanges(p, disrupted(corev1.PodReasonPreemptionByScheduler))
	require.Equal(t, []eventlog.Transition{eventlog.Preempted}, transitionsOf(cs))
	require.Equal(t, t0.Add(10*time.Second), *cs[0].apiTime)

	cs = podChanges(p, disrupted("EvictionByEvictionAPI"))
	require.Equal(t, []eventlog.Transition{eventlog.Evicted}, transitionsOf(cs))
	require.Equal(t, "EvictionByEvictionAPI", cs[0].reason)
	require.Equal(t, "removed", cs[0].message)

	q := disrupted("EvictionByEvictionAPI")
	require.Empty(t, podChanges(q, q.DeepCopy()), "a disruption is recorded once")
}

func TestPodChangesUnschedulableOnce(t *testing.T) {
	u := suitePod()
	u.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable,
		Message: "0/4 nodes are available", LastTransitionTime: at(1)}}

	cs := podChanges(suitePod(), u)
	require.Equal(t, []eventlog.Transition{eventlog.Unschedulable}, transitionsOf(cs))
	require.Equal(t, corev1.PodReasonUnschedulable, cs[0].reason)
	require.Equal(t, "0/4 nodes are available", cs[0].message)

	again := u.DeepCopy()
	again.Status.Conditions[0].Message = "0/4 nodes are available: 4 Insufficient nvidia.com/gpu"
	require.Empty(t, podChanges(u, again), "not on every retry of the scheduler")

	other := u.DeepCopy()
	other.Status.Conditions[0].Reason = "SchedulingGated"
	require.Empty(t, podChanges(suitePod(), other), "only the Unschedulable reason")
}

func TestJobChanges(t *testing.T) {
	cs := jobChanges(nil, suiteJob())
	require.Equal(t, []eventlog.Transition{eventlog.Created}, transitionsOf(cs))
	require.Equal(t, t0, *cs[0].apiTime)
	require.Equal(t, "s", cs[0].precision)

	done := suiteJob()
	done.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: at(22)}}
	cs = jobChanges(suiteJob(), done)
	require.Equal(t, []eventlog.Transition{eventlog.Succeeded}, transitionsOf(cs))
	require.Equal(t, t0.Add(22*time.Second), *cs[0].apiTime)
	require.Empty(t, jobChanges(done, done.DeepCopy()), "completion is recorded once")

	failed := suiteJob()
	failed.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: at(30)}}
	require.Equal(t, []eventlog.Transition{eventlog.Failed}, transitionsOf(jobChanges(suiteJob(), failed)))
}

// Pod lines take probe, job and tenant from the pod's labels; Job lines take probe and tenant from
// the Job's labels and job from its name, even when it has a job label.
func TestEventLabels(t *testing.T) {
	p := podEvent(suitePod())
	require.Equal(t, eventlog.Event{Kind: "Pod", Namespace: "scs-gang", Name: "p0", UID: "uid-p0",
		Probe: "gang", Job: "gang-a", Tenant: "t1", Priority: 1000, GPUs: 8}, p)

	j := suiteJob()
	j.Labels[eventlog.JobLabel] = "other"
	require.Equal(t, eventlog.Event{Kind: "Job", Namespace: "scs-gang-t1", Name: "gang-a", UID: "uid-gang-a",
		Probe: "gang", Job: "gang-a", Tenant: "t1", GPUs: 24}, jobEvent(j), "parallelism 3 times 8 GPUs, priority 0")

	j.Spec.Parallelism = nil
	j.Spec.Template.Spec.Containers[0].Resources.Requests = corev1.ResourceList{draGPUResource: resource.MustParse("2")}
	require.EqualValues(t, 2, jobEvent(j).GPUs, "parallelism defaults to 1; DRA GPUs count as podGPUs counts them")

	unlabeled := suitePod()
	unlabeled.Spec.Priority = nil
	unlabeled.Spec.Containers[0].Resources.Requests = nil
	require.Zero(t, podEvent(unlabeled).Priority)
	require.Zero(t, podEvent(unlabeled).GPUs)
}

// A Job's template is not defaulted like a Pod, so a template that sets GPUs only as limits, as the
// Suite's Jobs do, counts its limits. A request, when set, wins over the limit.
func TestJobEventCountsTemplateLimits(t *testing.T) {
	j := suiteJob()
	j.Spec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Limits: corev1.ResourceList{gpuResource: resource.MustParse("8")}}
	require.EqualValues(t, 24, jobEvent(j).GPUs, "parallelism 3 times 8 GPUs from limits")
	require.Nil(t, j.Spec.Template.Spec.Containers[0].Resources.Requests, "the Job is not changed")

	j.Spec.Template.Spec.Containers[0].Resources.Requests = corev1.ResourceList{gpuResource: resource.MustParse("4")}
	require.EqualValues(t, 12, jobEvent(j).GPUs, "parallelism 3 times 4 requested GPUs")
}

func TestSuiteLabeled(t *testing.T) {
	for _, tc := range []struct {
		labels map[string]string
		want   bool
	}{
		{labels: map[string]string{eventlog.ProbeLabel: "gang"}, want: true},
		{labels: map[string]string{eventlog.JobLabel: "gang-a"}, want: true},
		{labels: map[string]string{eventlog.TenantLabel: ""}, want: true},
		{labels: map[string]string{eventlog.LabelPrefix + "run-id": "r1"}},
		{labels: map[string]string{"app": "web"}},
		{},
	} {
		require.Equal(t, tc.want, suiteLabeled(tc.labels), tc.labels)
	}
}

// eventsWritten is how many lines rec has written to events.jsonl so far, buffered or not.
func eventsWritten(rec *Recorder) int64 {
	rec.eventLog.mutex.Lock()
	defer rec.eventLog.mutex.Unlock()
	return rec.eventLog.seq
}

// waitEvents waits until rec has written n lines to events.jsonl.
func waitEvents(t *testing.T, rec *Recorder, n int64) {
	t.Helper()
	require.Eventually(t, func() bool { return eventsWritten(rec) == n }, 10*time.Second, 10*time.Millisecond)
}

// startEventLog starts a recorder that writes events.jsonl to a new directory, with objs in the
// cluster from before the run.
func startEventLog(t *testing.T, objs ...runtime.Object) (*Recorder, *fake.Clientset, string) {
	t.Helper()
	client := fake.NewSimpleClientset(objs...)
	dir := filepath.Join(t.TempDir(), "kueue-1")
	rec, err := Start(context.Background(), client, HarnessOptions{Dir: dir})
	require.NoError(t, err)
	return rec, client, dir
}

// A run writes each change of a labeled Pod or Job to events.jsonl, in order, and nothing for
// unlabeled ones. The labeled pods request no GPUs, so results.json and timeline.csv, which
// observe fills, have no pod.
func TestFinishWritesEventLog(t *testing.T) {
	fastPoll(t)
	rec, client, dir := startEventLog(t)
	ctx := context.Background()

	web := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", CreationTimestamp: at(0), Labels: map[string]string{"app": "web"}}}
	_, err := client.CoreV1().Pods("default").Create(ctx, web, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = client.BatchV1().Jobs("default").Create(ctx, &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "system", Namespace: "default", CreationTimestamp: at(0)}}, metav1.CreateOptions{})
	require.NoError(t, err)

	pod := suitePod()
	pod.Spec.Containers[0].Resources.Requests = nil
	pods := client.CoreV1().Pods(pod.Namespace)
	_, err = pods.Create(ctx, pod, metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 1)
	for i, next := range []*corev1.Pod{boundPod(pod), startedPod(boundPod(pod)), succeededPod(startedPod(boundPod(pod)))} {
		_, err = pods.Update(ctx, next, metav1.UpdateOptions{})
		require.NoError(t, err)
		waitEvents(t, rec, int64(i+2))
	}
	require.NoError(t, pods.Delete(ctx, pod.Name, metav1.DeleteOptions{}))
	waitEvents(t, rec, 5)

	job := suiteJob()
	jobs := client.BatchV1().Jobs(job.Namespace)
	_, err = jobs.Create(ctx, job, metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 6)
	done := job.DeepCopy()
	done.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: at(22)}}
	_, err = jobs.Update(ctx, done, metav1.UpdateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 7)

	require.NoError(t, rec.Finish(ctx, dir, time.Minute, nil, 1, 0, DefaultBSLDFloor))

	got, err := eventlog.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err, "seq runs 1, 2, 3 and observed_at never falls")
	var trs []string
	for _, e := range got {
		trs = append(trs, e.Kind+" "+string(e.Transition))
	}
	require.Equal(t, []string{"Pod created", "Pod scheduled", "Pod running", "Pod succeeded", "Pod deleted", "Job created", "Job succeeded"}, trs,
		"the unlabeled pod and Job are left out")
	created := t0
	require.Equal(t, eventlog.Event{Schema: 1, Seq: 1, RunID: "kueue-1", ObservedAt: got[0].ObservedAt,
		APITime: &created, APITimePrecision: "s", Kind: "Pod", Namespace: "scs-gang", Name: "p0", UID: "uid-p0",
		Probe: "gang", Job: "gang-a", Tenant: "t1", Priority: 1000, Transition: eventlog.Created}, got[0])
	require.Equal(t, time.UTC, got[0].ObservedAt.Location())
	require.Equal(t, "n2", got[1].Node)
	require.Equal(t, "gang-a", got[6].Job)
	require.EqualValues(t, 24, got[6].GPUs, "parallelism 3 times 8 GPUs")

	var s Summary
	readJSON(t, filepath.Join(dir, "results.json"), &s)
	require.Zero(t, s.Pods, "pods without GPUs stay out of results.json")
	timeline, err := os.ReadFile(filepath.Join(dir, "timeline.csv")) // #nosec G304 -- a file this test created under t.TempDir()
	require.NoError(t, err)
	require.Equal(t, "namespace,pod,job,node,gpus,priority,phase,created,scheduled,finished\n", string(timeline))
	require.FileExists(t, filepath.Join(dir, "manifest.json"))
}

// A Pod or Job created before the run is left out, even when it changes or is deleted during the
// run, as results.json leaves out pods from before the run.
func TestEventLogSkipsObjectsFromBeforeTheRun(t *testing.T) {
	before := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	oldPod := suitePod()
	oldPod.Name, oldPod.UID, oldPod.CreationTimestamp = "old", "uid-old", before
	oldPod.Spec.Containers[0].Resources.Requests = nil
	oldJob := suiteJob()
	oldJob.Name, oldJob.UID, oldJob.CreationTimestamp = "old", "uid-old-job", before
	rec, client, dir := startEventLog(t, oldPod, oldJob)
	defer rec.halt()
	ctx := context.Background()

	pods := client.CoreV1().Pods(oldPod.Namespace)
	_, err := pods.Update(ctx, boundPod(oldPod), metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, pods.Delete(ctx, oldPod.Name, metav1.DeleteOptions{}))
	require.NoError(t, client.BatchV1().Jobs(oldJob.Namespace).Delete(ctx, oldJob.Name, metav1.DeleteOptions{}))
	// Each informer hands over changes in order, so the new objects' lines come after the old ones'.
	_, err = pods.Create(ctx, suitePod(), metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = client.BatchV1().Jobs(oldJob.Namespace).Create(ctx, suiteJob(), metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 2)
	rec.Abort()

	got, err := eventlog.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	var lines []string
	for _, e := range got {
		lines = append(lines, e.Kind+" "+e.Name+" "+string(e.Transition))
	}
	require.ElementsMatch(t, []string{"Pod p0 created", "Job gang-a created"}, lines)
}

// Start empties events.jsonl and removes manifest.json from a directory that holds an earlier run,
// so the directory never pairs the old manifest with the new event log.
func TestStartReplacesAnEarlierRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"run_id": "old-run"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte("old line\n"), 0o600))

	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{Dir: dir})
	require.NoError(t, err)
	defer rec.halt()
	defer rec.Abort()

	require.NoFileExists(t, filepath.Join(dir, "manifest.json"))
	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl")) // #nosec G304 -- a file this test created under t.TempDir()
	require.NoError(t, err)
	require.Empty(t, data)
}

// Start fails before watching when it cannot create events.jsonl.
func TestStartFailsWhenTheEventLogCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "events.jsonl"), 0o750))

	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{Dir: dir})

	require.Nil(t, rec)
	require.ErrorContains(t, err, "events.jsonl")
}

// Abort without Finish, as after a failed workflow, keeps the changes so far and stops the file, so
// later changes do not reach it.
func TestAbortClosesTheEventLog(t *testing.T) {
	rec, client, dir := startEventLog(t)
	defer rec.halt()
	pods := client.CoreV1().Pods("scs-gang")
	_, err := pods.Create(context.Background(), suitePod(), metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 1)

	rec.Abort()
	_, err = pods.Update(context.Background(), boundPod(suitePod()), metav1.UpdateOptions{})
	require.NoError(t, err)

	require.Never(t, func() bool { return eventsWritten(rec) != 1 }, 300*time.Millisecond, 20*time.Millisecond)
	got, err := eventlog.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, eventlog.Created, got[0].Transition)
}

// The command calls Abort after a Finish that returns an error, such as a run that did not drain.
// The second close does nothing and logs nothing.
func TestAbortAfterFailedFinish(t *testing.T) {
	fastPoll(t)
	logs := captureLog(t)
	rec, client, dir := startEventLog(t)
	_, err := client.CoreV1().Pods("scs-gang").Create(context.Background(), suitePod(), metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 1)
	jobs := []Job{{Name: "scs-gang/p", Namespace: "scs-gang", Submitted: time.Now(), Pods: 1, PodRegexp: "p[0-9]+"}}

	require.Error(t, rec.Finish(context.Background(), dir, 100*time.Millisecond, jobs, 1, 0, DefaultBSLDFloor))
	rec.Abort()

	log.Flush()
	require.NotContains(t, logs.String(), "events.jsonl")
	got, err := eventlog.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	require.Len(t, got, 1)
}

// A failed write of events.jsonl does not lose the run: Finish writes the other files and returns
// the error with the run's own.
func TestFinishReturnsTheEventLogError(t *testing.T) {
	fastPoll(t)
	logs := captureLog(t)
	rec, client, dir := startEventLog(t)
	// Closing the file underneath makes the flush fail.
	require.NoError(t, rec.eventLog.file.Close())
	_, err := client.CoreV1().Pods("scs-gang").Create(context.Background(), suitePod(), metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 1)
	jobs := []Job{{Name: "scs-gang/p", Namespace: "scs-gang", Submitted: time.Now(), Pods: 1, PodRegexp: "p[0-9]+"}}

	err = rec.Finish(context.Background(), dir, 100*time.Millisecond, jobs, 1, 0, DefaultBSLDFloor)

	require.ErrorContains(t, err, "cannot write events.jsonl")
	require.ErrorContains(t, err, "run did not drain")
	require.FileExists(t, filepath.Join(dir, "results.json"))
	require.FileExists(t, filepath.Join(dir, "manifest.json"))
	log.Flush()
	require.Regexp(t, `(?m)^E.*"Results: cannot finish events\.jsonl" err=(<\n\t|")cannot write events\.jsonl: `, logs.String())
}

// Abort logs a failed flush of events.jsonl as an error, with the error from close.
func TestAbortLogsTheEventLogError(t *testing.T) {
	logs := captureLog(t)
	rec, client, _ := startEventLog(t)
	defer rec.halt()
	// Closing the file underneath makes the flush fail.
	require.NoError(t, rec.eventLog.file.Close())
	_, err := client.CoreV1().Pods("scs-gang").Create(context.Background(), suitePod(), metav1.CreateOptions{})
	require.NoError(t, err)
	waitEvents(t, rec, 1)

	rec.Abort()

	log.Flush()
	require.Regexp(t, `(?m)^E.*"Results: cannot finish events\.jsonl" err=(<\n\t|")cannot write events\.jsonl: `, logs.String())
}

// close flushes once; a second close and later writes do nothing.
func TestEventLogCloseTwice(t *testing.T) {
	dir := t.TempDir()
	l, err := openEventLog(dir, time.Time{})
	require.NoError(t, err)
	l.write(podEvent(suitePod()), change{transition: eventlog.Created})

	require.NoError(t, l.close())
	require.NoError(t, l.close())
	l.write(podEvent(suitePod()), change{transition: eventlog.Deleted})

	got, err := eventlog.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	require.Len(t, got, 1)
}

// After a failed write, close reports it, and the line that failed and every later one are dropped.
func TestEventLogKeepsTheFirstError(t *testing.T) {
	l, err := openEventLog(t.TempDir(), time.Time{})
	require.NoError(t, err)
	l.write(podEvent(suitePod()), change{transition: "bogus"})
	l.write(podEvent(suitePod()), change{transition: eventlog.Created})

	err = l.close()
	require.ErrorContains(t, err, `cannot write events.jsonl: seq 1: unknown transition "bogus"`)
	require.EqualValues(t, 1, l.seq, "nothing is written after the failure")
}
