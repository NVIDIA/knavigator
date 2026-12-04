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
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/NVIDIA/knavigator/pkg/eventlog"
)

// eventLog writes the Pod and Job transitions of the run to events.jsonl, in the pkg/eventlog
// format, as the Suite's recorder does. It has its own mutex, so a write never waits on the
// recorder's, and seq and observed_at rise together.
type eventLog struct {
	mutex sync.Mutex
	// dir is the results directory, where probes.json is written next to events.jsonl.
	dir   string
	file  *os.File
	enc   *eventlog.Encoder
	runID string
	// start is the start of the run; an object created before it is left out, as observe leaves out pods.
	start  time.Time
	seq    int64
	closed bool
	// err is the first failed write. Later changes are dropped, so the file has no gap in seq.
	err error
}

// openEventLog creates dir and an empty events.jsonl in it, for the run that started at start. It
// removes a probes.json of an earlier run, so the events of this run are never read with the probes
// of another, even when the process is killed before it writes its own.
func openEventLog(dir string, start time.Time) (*eventLog, error) {
	id, err := runID(dir)
	if err != nil {
		return nil, err
	}
	if err := prepareDir(dir); err != nil {
		return nil, err
	}
	// Not in prepareDir: Finish calls prepareDir after it writes probes.json.
	if err := os.Remove(filepath.Join(dir, "probes.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := os.Create(filepath.Join(dir, "events.jsonl")) // #nosec G304 -- events.jsonl in the -results directory the user chose
	if err != nil {
		return nil, err
	}
	return &eventLog{dir: dir, file: f, enc: eventlog.NewEncoder(f), runID: id, start: start}, nil
}

// write adds one line for change c of the object that e describes. ObservedAt is the host clock.
func (l *eventLog) write(e eventlog.Event, c change) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.closed || l.err != nil {
		return
	}
	l.seq++
	e.Schema, e.Seq, e.RunID, e.ObservedAt = eventlog.SchemaVersion, l.seq, l.runID, time.Now().UTC()
	e.Transition, e.APITime, e.APITimePrecision = c.transition, c.apiTime, c.precision
	e.Node, e.Reason, e.Message = c.node, c.reason, c.message
	if err := l.enc.Encode(e); err != nil {
		l.err = fmt.Errorf("cannot write events.jsonl: %w", err)
	}
}

// close stops further writes, flushes and closes the file, and returns the first error of the run.
// Only the first call does anything, and a nil eventLog has nothing to close.
func (l *eventLog) close() error {
	if l == nil {
		return nil
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	err := l.err
	if err == nil {
		if ferr := l.enc.Flush(); ferr != nil {
			err = fmt.Errorf("cannot write events.jsonl: %w", ferr)
		}
	}
	if cerr := l.file.Close(); cerr != nil {
		err = errors.Join(err, fmt.Errorf("cannot close events.jsonl: %w", cerr))
	}
	return err
}

// pod records the changes from old to cur; old is nil when the informer adds the pod.
func (l *eventLog) pod(old, cur interface{}) {
	p, ok := cur.(*corev1.Pod)
	if !ok || !l.inRun(p) {
		return
	}
	var o *corev1.Pod
	if old != nil {
		if o, ok = old.(*corev1.Pod); !ok {
			return
		}
	}
	e := podEvent(p)
	for _, c := range podChanges(o, p) {
		l.write(e, c)
	}
}

// job records the changes from old to cur; old is nil when the informer adds the Job.
func (l *eventLog) job(old, cur interface{}) {
	j, ok := cur.(*batchv1.Job)
	if !ok || !l.inRun(j) {
		return
	}
	var o *batchv1.Job
	if old != nil {
		if o, ok = old.(*batchv1.Job); !ok {
			return
		}
	}
	e := jobEvent(j)
	for _, c := range jobChanges(o, j) {
		l.write(e, c)
	}
}

// deleted records the deletion of a Pod or Job.
func (l *eventLog) deleted(obj interface{}) {
	if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = d.Obj
	}
	var e eventlog.Event
	var deletedAt *metav1.Time
	switch o := obj.(type) {
	case *corev1.Pod:
		if !l.inRun(o) {
			return
		}
		e, deletedAt = podEvent(o), o.DeletionTimestamp
	case *batchv1.Job:
		if !l.inRun(o) {
			return
		}
		e, deletedAt = jobEvent(o), o.DeletionTimestamp
	default:
		return
	}
	c := change{transition: eventlog.Deleted}
	if deletedAt != nil {
		c.apiTime, c.precision = secTime(*deletedAt), "s"
	}
	l.write(e, c)
}

// inRun reports whether obj has a Suite label and was created after the run started.
func (l *eventLog) inRun(obj metav1.Object) bool {
	return suiteLabeled(obj.GetLabels()) && !obj.GetCreationTimestamp().Time.Before(l.start)
}

// suiteLabeled reports whether labels hold the Suite's probe, job or tenant label.
func suiteLabeled(labels map[string]string) bool {
	for _, key := range []string{eventlog.ProbeLabel, eventlog.JobLabel, eventlog.TenantLabel} {
		if _, ok := labels[key]; ok {
			return true
		}
	}
	return false
}

// podEvent is the part of a pod's line that does not depend on the change: probe, job and tenant
// from its own labels, and its GPUs counted as the recorder counts them.
func podEvent(p *corev1.Pod) eventlog.Event {
	e := eventlog.Event{
		Kind: "Pod", Namespace: p.Namespace, Name: p.Name, UID: string(p.UID),
		Probe: p.Labels[eventlog.ProbeLabel], Job: p.Labels[eventlog.JobLabel], Tenant: p.Labels[eventlog.TenantLabel],
		GPUs: int64(math.Round(podGPUs(p))),
	}
	if p.Spec.Priority != nil {
		e.Priority = *p.Spec.Priority
	}
	return e
}

// jobEvent is the part of a Job's line that does not depend on the change. Job is the Job's own
// name, as in the Suite, and GPUs are its parallelism times the GPUs of one pod of its template.
func jobEvent(j *batchv1.Job) eventlog.Event {
	pods := int64(1)
	if j.Spec.Parallelism != nil {
		pods = int64(*j.Spec.Parallelism)
	}
	perPod := int64(math.Round(templateGPUs(j.Spec.Template.Spec)))
	return eventlog.Event{
		Kind: "Job", Namespace: j.Namespace, Name: j.Name, UID: string(j.UID),
		Probe: j.Labels[eventlog.ProbeLabel], Job: j.Name, Tenant: j.Labels[eventlog.TenantLabel],
		GPUs: pods * perPod,
	}
}

// templateGPUs counts the GPUs of one pod of a Job's template as podGPUs counts a pod. The API
// server sets a container's missing requests from its limits only on a Pod, not on a template, so a
// template that gives only limits counts its limits.
func templateGPUs(spec corev1.PodSpec) float64 {
	pod := &corev1.Pod{Spec: *spec.DeepCopy()}
	for i := range pod.Spec.Containers {
		r := &pod.Spec.Containers[i].Resources
		for name, q := range r.Limits {
			if _, ok := r.Requests[name]; !ok {
				if r.Requests == nil {
					r.Requests = corev1.ResourceList{}
				}
				r.Requests[name] = q
			}
		}
	}
	return podGPUs(pod)
}

// change is one transition found by comparing two versions of an object. The transitions and
// their times follow the Suite's recorder (pkg/recorder/changes.go at e5968b1), so a reader sees
// the same lines from either tool.
type change struct {
	transition eventlog.Transition
	apiTime    *time.Time
	precision  string
	node       string
	reason     string
	message    string
}

// secTime is t in UTC, or nil when t is not set.
func secTime(t metav1.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t.UTC()
	return &v
}

func podCondition(p *corev1.Pod, t corev1.PodConditionType) *corev1.PodCondition {
	for i := range p.Status.Conditions {
		if p.Status.Conditions[i].Type == t {
			return &p.Status.Conditions[i]
		}
	}
	return nil
}

// podChanges returns, in order, the transitions between old and cur. A nil old means cur was just
// added; a pod that has already progressed then gives every transition it has passed, as for the
// informer's first list.
func podChanges(old, cur *corev1.Pod) []change {
	var out []change
	if old == nil {
		out = append(out, change{transition: eventlog.Created, apiTime: secTime(cur.CreationTimestamp), precision: "s"})
		old = &corev1.Pod{}
	}
	if old.Spec.NodeName == "" && cur.Spec.NodeName != "" {
		c := change{transition: eventlog.Scheduled, node: cur.Spec.NodeName}
		if sc := podCondition(cur, corev1.PodScheduled); sc != nil && sc.Status == corev1.ConditionTrue {
			c.apiTime, c.precision = secTime(sc.LastTransitionTime), "s"
		}
		out = append(out, c)
	}
	// Once per change of the PodScheduled condition, not on every retry of the scheduler.
	if nc := podCondition(cur, corev1.PodScheduled); nc != nil && nc.Status == corev1.ConditionFalse && nc.Reason == corev1.PodReasonUnschedulable {
		oc := podCondition(old, corev1.PodScheduled)
		if oc == nil || oc.Status != nc.Status || oc.Reason != nc.Reason {
			out = append(out, change{transition: eventlog.Unschedulable, apiTime: secTime(nc.LastTransitionTime), precision: "s", reason: nc.Reason, message: nc.Message})
		}
	}
	if old.Status.Phase != corev1.PodRunning && cur.Status.Phase == corev1.PodRunning {
		c := change{transition: eventlog.Running}
		if len(cur.Status.ContainerStatuses) > 0 && cur.Status.ContainerStatuses[0].State.Running != nil {
			c.apiTime, c.precision = secTime(cur.Status.ContainerStatuses[0].State.Running.StartedAt), "s"
		} else if cur.Status.StartTime != nil {
			c.apiTime, c.precision = secTime(*cur.Status.StartTime), "s"
		}
		out = append(out, c)
	}
	if old.Status.Phase != cur.Status.Phase && (cur.Status.Phase == corev1.PodSucceeded || cur.Status.Phase == corev1.PodFailed) {
		c := change{transition: eventlog.Succeeded, reason: cur.Status.Reason}
		if cur.Status.Phase == corev1.PodFailed {
			c.transition = eventlog.Failed
		}
		if len(cur.Status.ContainerStatuses) > 0 && cur.Status.ContainerStatuses[0].State.Terminated != nil {
			c.apiTime, c.precision = secTime(cur.Status.ContainerStatuses[0].State.Terminated.FinishedAt), "s"
		}
		out = append(out, c)
	}
	if nd := podCondition(cur, corev1.DisruptionTarget); nd != nil && nd.Status == corev1.ConditionTrue {
		if od := podCondition(old, corev1.DisruptionTarget); od == nil || od.Status != corev1.ConditionTrue {
			c := change{transition: eventlog.Evicted, apiTime: secTime(nd.LastTransitionTime), precision: "s", reason: nd.Reason, message: nd.Message}
			if nd.Reason == corev1.PodReasonPreemptionByScheduler {
				c.transition = eventlog.Preempted
			}
			out = append(out, c)
		}
	}
	for i := range out {
		if out[i].apiTime == nil {
			out[i].precision = ""
		}
	}
	return out
}

// jobCondition reports whether condition t is True on j, with its time.
func jobCondition(j *batchv1.Job, t batchv1.JobConditionType) (bool, metav1.Time) {
	if j == nil {
		return false, metav1.Time{}
	}
	for _, c := range j.Status.Conditions {
		if c.Type == t && c.Status == corev1.ConditionTrue {
			return true, c.LastTransitionTime
		}
	}
	return false, metav1.Time{}
}

// jobChanges returns a Job's transitions between old and cur, old nil when it was just added:
// created, then succeeded or failed when its Complete or Failed condition turns True. A Job's
// creation is its submission, since under Kueue a queued Job has no pods yet.
func jobChanges(old, cur *batchv1.Job) []change {
	var out []change
	if old == nil {
		out = append(out, change{transition: eventlog.Created, apiTime: secTime(cur.CreationTimestamp), precision: "s"})
	}
	for _, x := range []struct {
		condition  batchv1.JobConditionType
		transition eventlog.Transition
	}{{batchv1.JobComplete, eventlog.Succeeded}, {batchv1.JobFailed, eventlog.Failed}} {
		now, at := jobCondition(cur, x.condition)
		was, _ := jobCondition(old, x.condition)
		if now && !was {
			c := change{transition: x.transition, apiTime: secTime(at)}
			if c.apiTime != nil {
				c.precision = "s"
			}
			out = append(out, c)
		}
	}
	return out
}
