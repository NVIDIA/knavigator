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
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	log "k8s.io/klog/v2"
)

// Only pods requesting one of these resources are recorded; make it a flag if other accelerators matter.
const gpuResource corev1.ResourceName = "nvidia.com/gpu"

// draGPUResource requests GPUs from the NVIDIA DRA driver's DeviceClass. Node capacity is still
// read from gpuResource, which virtual nodes publish next to their GPU ResourceSlices.
const draGPUResource corev1.ResourceName = "deviceclass.resource.kubernetes.io/gpu.nvidia.com"

// A variable so tests can poll quickly.
var pollInterval = 5 * time.Second

// Recorder watches GPU pods created after it starts.
type Recorder struct {
	client kubernetes.Interface
	start  time.Time
	stop   chan struct{}
	halted sync.Once
	mutex  sync.Mutex
	pods   map[types.UID]*Pod
	pusher *Pusher
	events map[types.UID]*Event
	// Occurrences an event had before the run, left out of its count during the run.
	eventsBefore map[types.UID]int32
	harness      *harnessStart
	// offset is the API server clock minus the host's, when the two disagree.
	offset time.Duration
	// rackLabel is the node label that names each node's rack; empty gives a null
	// gpu_fragmentation_rack.
	rackLabel string
	// bsldFloor is -results.bsld-floor for the interim summaries; zero means DefaultBSLDFloor.
	bsldFloor time.Duration
	// info is what the run ran, set by SetRunInfo for manifest.json.
	info RunInfo
	// probes are the probes the run ended, set by SetProbes for probes.json.
	probes []Probe
	// watch counts the informers' watch errors and relists, for manifest.json.
	watch watchErrors
	// hostStart is when Start was called, on the host's clock, for manifest.json.
	hostStart time.Time
	// eventLog writes events.jsonl; nil when HarnessOptions.Dir is empty.
	eventLog *eventLog
}

// Start begins watching pods and returns once the watch cache has synced. It refuses to start while
// GPU pods from before the run are active, unless opts.AllowLeftovers is set. A restart of a
// control-plane container, or of any container in opts.RestartNamespaces, during the run fails it,
// and so do start and end clock measurements 2s or more apart. With opts.Dir set, it also creates
// events.jsonl there and writes to it every change of a Pod or Job that has a Suite label and was
// created after the run started.
func Start(ctx context.Context, client kubernetes.Interface, opts HarnessOptions) (*Recorder, error) {
	hostStart := time.Now()
	harness, err := startHarness(ctx, client, opts)
	if err != nil {
		return nil, err
	}
	// The API server's own stamp; a pod stamped before it is left out, so a clock that moves back
	// during the run can leave out pods of the run.
	start := time.Now().Truncate(time.Second)
	if harness.clock != nil {
		start = harness.clock.at
	}
	r := &Recorder{
		client: client,
		start:  start,
		offset: harness.skew(),
		stop:   make(chan struct{}),
		pods:   make(map[types.UID]*Pod),
		events: make(map[types.UID]*Event),

		eventsBefore: make(map[types.UID]int32),
		harness:      harness,
		hostStart:    hostStart,
	}
	if opts.Dir != "" {
		if r.eventLog, err = openEventLog(opts.Dir, r.start); err != nil {
			return nil, err
		}
	}
	// A Start that fails after events.jsonl was created closes it.
	started := false
	defer func() {
		if !started {
			_ = r.eventLog.close()
		}
	}()

	informer, err := r.watch.informer(client, &corev1.Pod{}, &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return client.CoreV1().Pods(metav1.NamespaceAll).List(ctx, opts)
		},
		WatchFuncWithContext: func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
			return client.CoreV1().Pods(metav1.NamespaceAll).Watch(ctx, opts)
		},
	})
	if err != nil {
		return nil, err
	}
	_, err = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj interface{}) { r.observe(obj, false) },
		UpdateFunc: func(_, obj interface{}) { r.observe(obj, false) },
		DeleteFunc: func(obj interface{}) {
			if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj = d.Obj
			}
			r.observe(obj, true)
		},
	})
	if err != nil {
		return nil, err
	}

	eventInformer, err := r.watch.informer(client, &corev1.Event{}, &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return client.CoreV1().Events(metav1.NamespaceAll).List(ctx, opts)
		},
		WatchFuncWithContext: func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
			return client.CoreV1().Events(metav1.NamespaceAll).Watch(ctx, opts)
		},
	})
	if err != nil {
		return nil, err
	}
	_, err = eventInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    r.observeEvent,
		UpdateFunc: func(_, obj interface{}) { r.observeEvent(obj) },
	})
	if err != nil {
		return nil, err
	}

	informers := []cache.SharedIndexInformer{informer, eventInformer}
	if r.eventLog != nil {
		jobInformer, err := r.watchTransitions(client, informer)
		if err != nil {
			return nil, err
		}
		informers = append(informers, jobInformer)
	}

	synced := make([]cache.InformerSynced, 0, len(informers))
	for _, inf := range informers {
		go inf.Run(r.stop)
		synced = append(synced, inf.HasSynced)
	}
	if !cache.WaitForCacheSync(ctx.Done(), synced...) {
		r.halt()
		return nil, fmt.Errorf("informers failed to sync")
	}
	r.watch.synced.Store(true)
	started = true
	return r, nil
}

// watchTransitions adds the events.jsonl handler to podInformer, next to observe, since observe
// keeps no old version of a pod to compare with. It returns a new Job informer with the same
// handler for Jobs, for Start to run.
func (r *Recorder) watchTransitions(client kubernetes.Interface, podInformer cache.SharedIndexInformer) (cache.SharedIndexInformer, error) {
	_, err := podInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj interface{}) { r.eventLog.pod(nil, obj) },
		UpdateFunc: r.eventLog.pod,
		DeleteFunc: r.eventLog.deleted,
	})
	if err != nil {
		return nil, err
	}
	jobInformer, err := r.watch.informer(client, &batchv1.Job{}, &cache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return client.BatchV1().Jobs(metav1.NamespaceAll).List(ctx, opts)
		},
		WatchFuncWithContext: func(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
			return client.BatchV1().Jobs(metav1.NamespaceAll).Watch(ctx, opts)
		},
	})
	if err != nil {
		return nil, err
	}
	_, err = jobInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj interface{}) { r.eventLog.job(nil, obj) },
		UpdateFunc: r.eventLog.job,
		DeleteFunc: r.eventLog.deleted,
	})
	if err != nil {
		return nil, err
	}
	return jobInformer, nil
}

// PushTo sends metrics to a Pushgateway every interval and again when the run ends. Besides the
// pod gauges, it pushes the summary of the run so far, using the jobs submitted up to that point.
func (r *Recorder) PushTo(ctx context.Context, url, run string, interval time.Duration, jobs func() []Job, speedup float64) {
	r.pusher = NewPusher(url, run)
	r.pusher.SetSpeedup(speedup)
	// Pushes continue while a stopped run drains, after ctx is canceled.
	ctx = context.WithoutCancel(ctx)
	r.pusher.Start(r.snapshot, func(pods []Pod) (Summary, error) {
		return r.partial(ctx, pods, jobs(), speedup)
	}, interval)
}

// partial summarizes the run so far, in simulated time.
func (r *Recorder) partial(ctx context.Context, pods []Pod, jobs []Job, speedup float64) (Summary, error) {
	list, err := r.listNodes(ctx)
	if err != nil {
		return Summary{}, err
	}
	nodes, racks, capacity, maxNode := r.gpuCapacity(list)
	held, _ := r.heldGPUs(nodes)
	floor := r.bsldFloor
	if floor <= 0 {
		floor = DefaultBSLDFloor
	}
	if speedup > 1 {
		floor = time.Duration(float64(floor) / speedup)
	}
	s := Summarize(pods, r.onServerClock(jobs), capacity, latest(r.now(), lastRecorded(pods)), Options{MaxNodeGPUs: maxNode, NodeGPUs: nodes, NodeHeldGPUs: held, NodeRacks: racks, BSLDFloor: floor, Speedup: speedup})
	if speedup > 1 {
		s.ScaleTime(speedup)
	}
	return s, nil
}

// ReportEvery writes the summary of the run so far to dir/partial-<n>.json every interval, so a
// run that never drains still leaves numbers behind. Each file covers the whole run to that point.
func (r *Recorder) ReportEvery(ctx context.Context, dir string, interval time.Duration, jobs func() []Job, speedup float64) {
	// Numbering restarts at 1, so files left by an earlier run would look current.
	if old, _ := filepath.Glob(filepath.Join(dir, "partial-*.json")); len(old) > 0 {
		log.Infof("Results: removing %d partial files from an earlier run", len(old))
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
	// Reports continue while a stopped run drains, after ctx is canceled; Finish or Abort ends them.
	ctx = context.WithoutCancel(ctx)
	go func() {
		for n := 1; ; n++ {
			select {
			case <-r.stop:
				return
			case <-time.After(interval):
			}
			s, err := r.partial(ctx, r.snapshot(), jobs(), speedup)
			if err == nil {
				err = writeJSON(filepath.Join(dir, fmt.Sprintf("partial-%03d.json", n)), s)
			}
			if err != nil {
				log.Warningf("Results: partial report %d failed: %v", n, err)
			}
		}
	}()
}

// halt stops the informers and partial reports once, whichever of Finish and Abort comes first.
func (r *Recorder) halt() {
	r.halted.Do(func() {
		if r.stop != nil {
			close(r.stop)
		}
	})
}

// Abort closes events.jsonl, writes probes.json next to it, and marks a run that ended early as
// aborted, so dashboards do not show its last numbers as live. The run's context may already be
// canceled, so the push gets its own.
func (r *Recorder) Abort() {
	r.halt()
	if err := errors.Join(r.closeEventLog()); err != nil {
		log.Warningf("Results: %v", err)
	}
	if r.pusher == nil {
		return
	}
	r.pusher.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := r.pusher.Abort(ctx, r.snapshot()); err != nil {
		log.Warningf("Results: push of the aborted run failed: %v", err)
	}
}

func (r *Recorder) observeEvent(obj interface{}) {
	e, ok := obj.(*corev1.Event)
	if !ok || !keepEvent(e) {
		return
	}
	ev := toEvent(e)

	r.mutex.Lock()
	defer r.mutex.Unlock()
	if ev.Time.Before(r.start) {
		r.eventsBefore[e.UID] = ev.Count
		return
	}
	ev.Count -= r.eventsBefore[e.UID]
	if _, seen := r.events[e.UID]; !seen && len(r.events) >= maxEvents {
		return
	}
	r.events[e.UID] = &ev
}

func (r *Recorder) eventList() []Event {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	events := make([]Event, 0, len(r.events))
	for _, e := range r.events {
		events = append(events, *e)
	}
	return events
}

func (r *Recorder) observe(obj interface{}, deleted bool) {
	pod, ok := obj.(*corev1.Pod)
	// YuniKorn gang placeholders hold GPUs but run no work; counting them inflates GPU hours.
	if !ok || pod.CreationTimestamp.Time.Before(r.start) || isPlaceholder(pod) {
		return
	}
	gpus := podGPUs(pod)
	if gpus == 0 {
		return
	}
	now := r.now()

	r.mutex.Lock()
	defer r.mutex.Unlock()

	p, ok := r.pods[pod.UID]
	if !ok {
		p = &Pod{Namespace: pod.Namespace, Name: pod.Name, GPUs: gpus, Created: pod.CreationTimestamp.Time}
		if pod.Spec.Priority != nil {
			p.Priority = int(*pod.Spec.Priority)
		}
		r.pods[pod.UID] = p
	}
	// A removed pod stays removed; later updates report the terminal phase it was given on the way out.
	if p.Phase != phaseDeleted {
		p.Phase = string(pod.Status.Phase)
	}
	if pod.Spec.NodeName != "" {
		p.Node = pod.Spec.NodeName
		if p.Scheduled.IsZero() {
			p.Scheduled = scheduledTime(pod, now)
		}
	}
	if p.Finished.IsZero() {
		switch {
		case pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed:
			p.Finished = finishedTime(pod, now)
			// Since Kubernetes 1.27 a deleted or preempted pod first turns Failed, then disappears.
			if pod.Status.Phase == corev1.PodFailed && removed(pod) {
				p.Phase = phaseDeleted
			}
		case deleted:
			p.Finished = now
			p.Phase = phaseDeleted
		}
	}
}

func podGPUs(pod *corev1.Pod) float64 {
	var n float64
	for _, c := range pod.Spec.Containers {
		for _, name := range []corev1.ResourceName{gpuResource, draGPUResource} {
			if q, ok := c.Resources.Requests[name]; ok {
				n += q.AsApproximateFloat64()
			}
		}
	}
	return n
}

// removed reports whether the pod is being deleted or was disrupted by preemption or eviction.
func removed(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return true
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.DisruptionTarget && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func scheduledTime(pod *corev1.Pod, fallback time.Time) time.Time {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionTrue {
			return c.LastTransitionTime.Time
		}
	}
	return fallback
}

func finishedTime(pod *corev1.Pod, fallback time.Time) time.Time {
	var t time.Time
	for _, s := range pod.Status.ContainerStatuses {
		if s.State.Terminated != nil {
			t = latest(t, s.State.Terminated.FinishedAt.Time)
		}
	}
	if t.IsZero() {
		return fallback
	}
	return t
}

// now is the time on the API server's clock, which pod and event timestamps use.
func (r *Recorder) now() time.Time {
	return time.Now().Add(r.offset)
}

// onServerClock moves the jobs' submission times, taken on the host, to the API server's clock; an
// unknown one stays zero.
func (r *Recorder) onServerClock(jobs []Job) []Job {
	out := slices.Clone(jobs)
	for i := range out {
		if !out[i].Submitted.IsZero() {
			out[i].Submitted = out[i].Submitted.Add(r.offset)
		}
	}
	return out
}

// lastRecorded is the latest time a pod was created, placed or finished.
func lastRecorded(pods []Pod) time.Time {
	var last time.Time
	for _, p := range pods {
		last = latest(latest(latest(last, p.Created), p.Scheduled), p.Finished)
	}
	return last
}

func (r *Recorder) snapshot() []Pod {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	pods := make([]Pod, 0, len(r.pods))
	for _, p := range r.pods {
		pods = append(pods, *p)
	}
	sort.Slice(pods, func(i, j int) bool {
		if !pods[i].Created.Equal(pods[j].Created) {
			return pods[i].Created.Before(pods[j].Created)
		}
		return pods[i].Name < pods[j].Name
	})
	return pods
}

// idle reports whether every job has placed and finished its pods and no recorded pod is still active.
func idle(pods []Pod, jobs []Job) bool {
	assignJobs(pods, jobs)
	seen := map[string]int{}
	for _, p := range pods {
		if p.Finished.IsZero() {
			return false
		}
		// An evicted pod does not finish its job: the controller creates a replacement. A pod that
		// ended without ever being placed does not either.
		if !p.Scheduled.IsZero() && p.Phase != phaseDeleted {
			seen[p.Job]++
		}
	}
	for _, j := range jobs {
		if seen[j.Name] < j.Pods {
			return false
		}
	}
	return true
}

// Finish waits until the run drains or the timeout passes, then closes events.jsonl, writes
// probes.json next to it, and writes the results into dir: results.json, timeline.csv, events.csv
// and manifest.json. When it stops before the first file, or cannot write probes.json, it writes none
// of these four; events.jsonl, which Start created, keeps the changes so far. A run that fails its
// checks writes all four, then returns the failure, together with any error of events.jsonl.
func (r *Recorder) Finish(ctx context.Context, dir string, timeout time.Duration, jobs []Job, speedup float64, stall, bsldFloor time.Duration) error {
	defer r.halt()
	if r.pusher != nil {
		defer r.pusher.Stop()
	}

	deadline := time.Now().Add(timeout)
	drained, stalled := true, false
	lastProgress, lastCount := time.Now(), -1
	// Two idle polls in a row give controllers time to create the next pods.
	for idleCount := 0; idleCount < 2; {
		if time.Now().After(deadline) {
			log.Warningf("Results: run did not drain within %s; recording pods as they are", timeout)
			drained = false
			break
		}
		pods := r.snapshot()
		if idle(pods, jobs) {
			idleCount++
		} else {
			idleCount = 0
		}
		if n := progress(pods); n != lastCount {
			lastCount, lastProgress = n, time.Now()
		} else if stall > 0 && idleCount == 0 && time.Since(lastProgress) > stall {
			log.Warningf("Results: no pod was placed or finished for %s; stopping the run and recording pods as they are", stall)
			drained, stalled = false, true
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	harness, err := r.harness.finish(ctx, r.client)
	if err != nil {
		return err
	}
	imagePods, err := watchedPods(ctx, r.client, r.info.ImageNamespaces)
	if err != nil {
		return err
	}
	end := r.now()
	if harness.end != nil {
		end = latest(end, harness.end.at)
	}
	nodeList, err := r.listNodes(ctx)
	if err != nil {
		return err
	}
	nodes, racks, capacity, maxNode := r.gpuCapacity(nodeList)
	held, heldTotal := r.heldGPUs(nodes)
	if r.harness.leftoverGPUs != nil && capacity <= 0 {
		log.Warningf("Results: GPU capacity is %g after subtracting the %g GPUs that pods from before the run hold; gpu_utilization and idle_waiting_gpu_hours read 0", capacity, heldTotal)
	}
	if r.rackLabel != "" && len(racks) == 0 {
		log.Warningf("Results: no GPU node has the label %q", r.rackLabel)
	}
	pods := r.snapshot()
	end = latest(end, lastRecorded(pods))
	events := r.eventList()
	realFloor := bsldFloor
	if speedup > 1 {
		// Runtimes are measured in real time; the floor is given in simulated time.
		realFloor = time.Duration(float64(bsldFloor) / speedup)
	}
	summary := Summarize(pods, r.onServerClock(jobs), capacity, end, Options{MaxNodeGPUs: maxNode, NodeGPUs: nodes, NodeHeldGPUs: held, NodeRacks: racks, BSLDFloor: realFloor, Speedup: speedup})
	summary.PreemptionEvents = preemptionEvents(events)
	summary.Stalled = stalled
	summary.Harness = harness
	if speedup > 1 {
		summary.ScaleTime(speedup)
	}
	if r.pusher != nil {
		r.pusher.Stop()
		if err := r.pusher.Final(ctx, summary, pods); err != nil {
			log.Warningf("Results: final push failed: %v", err)
		}
	}
	log.Infof("Results: %d pods (%d unscheduled), %d/%d jobs started, makespan %.0fs, GPU utilization %.1f%%, job wait p95 %.0fs",
		summary.Pods, summary.PodsUnscheduled, summary.JobsStarted, summary.Jobs,
		summary.MakespanSec, 100*summary.GPUUtilization, summary.JobWaitSec.P95)

	// events.jsonl stops before the other files are written. Its error does not lose the run. An
	// error of probes.json does, because the Suite cannot read events.jsonl without probes.json, so
	// a manifest.json would mark an incomplete set as complete.
	eventLogErr, probesErr := r.closeEventLog()
	if probesErr != nil {
		return errors.Join(eventLogErr, probesErr)
	}
	if eventLogErr != nil {
		log.Warningf("Results: %v", eventLogErr)
	}
	m, err := r.manifest(ctx, dir, nodeList, nodes, harness, imagesOf(imagePods), speedup, bsldFloor)
	if err != nil {
		return err
	}
	// The new manifest.json is written last, so a directory that has one holds a complete set from one run.
	if err := prepareDir(dir); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "results.json"), summary); err != nil {
		return err
	}
	if err := writeTimeline(filepath.Join(dir, "timeline.csv"), pods); err != nil {
		return err
	}
	if err := writeEvents(filepath.Join(dir, "events.csv"), events); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "manifest.json"), m); err != nil {
		return err
	}
	return errors.Join(eventLogErr, harness.check(), summary.check(drained), summary.Overbooking.check())
}

// prepareDir creates dir and removes a stale manifest.json from it, so a directory with
// manifest.json holds the files of one run only.
func prepareDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- results are read by other users and tools, e.g. a host user reading what a container wrote as root
		return err
	}
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// writeJSON writes v as indented JSON with a trailing newline, as results.json and manifest.json are
// written.
func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // #nosec G301 -- same readers as the results directory created by prepareDir
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644) // #nosec G306 -- same readers as the results directory; events.csv and timeline.csv are 0666 less umask
}

// progress counts placements and completions; a run that stops changing it is not advancing.
func progress(pods []Pod) int {
	var n int
	for _, p := range pods {
		if !p.Scheduled.IsZero() {
			n++
		}
		if !p.Finished.IsZero() {
			n++
		}
	}
	return n
}

// SetRackLabel names the node label that holds each node's rack, for rack fragmentation.
func (r *Recorder) SetRackLabel(label string) {
	r.rackLabel = label
}

// SetBSLDFloor sets the bounded slowdown floor, in simulated time, for the interim summaries
// that PushTo and ReportEvery write; Finish takes its own.
func (r *Recorder) SetBSLDFloor(d time.Duration) {
	r.bsldFloor = d
}

// listNodes lists every node once per summary, for gpuCapacity and, at the end of the run, for
// manifest.json too.
func (r *Recorder) listNodes(ctx context.Context) ([]corev1.Node, error) {
	list, err := r.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}
	return list.Items, nil
}

// gpuCapacity reads allocatable GPUs per node in list, their sum less the GPUs that pods from
// before the run hold on those nodes under AllowLeftovers, the biggest node's size, and the rack of
// each GPU node that has the rack label.
func (r *Recorder) gpuCapacity(list []corev1.Node) (nodes map[string]float64, racks map[string]string, total, maxNode float64) {
	nodes = map[string]float64{}
	racks = map[string]string{}
	for _, node := range list {
		if q, ok := node.Status.Allocatable[gpuResource]; ok {
			g := q.AsApproximateFloat64()
			nodes[node.Name] = g
			total += g
			maxNode = math.Max(maxNode, g)
			if rack, ok := node.Labels[r.rackLabel]; ok {
				racks[node.Name] = rack
			}
		}
	}
	// The final summary and every interim push use this, so they agree.
	_, held := r.heldGPUs(nodes)
	return nodes, racks, total - held, maxNode
}

// heldGPUs maps each of nodes to the GPUs that pods from before the run, let stay by AllowLeftovers,
// hold on it, and sums them; nil without the flag. A node gone by the end of the run is not counted,
// and neither are the pods on it.
func (r *Recorder) heldGPUs(nodes map[string]float64) (held map[string]float64, total float64) {
	if r.harness.leftoverByNode == nil {
		return nil, 0
	}
	held = map[string]float64{}
	for node, g := range r.harness.leftoverByNode {
		if _, ok := nodes[node]; ok {
			held[node] = g
			total += g
		}
	}
	return held, total
}

func writeTimeline(path string, pods []Pod) error {
	f, err := os.Create(path) // #nosec G304 -- timeline.csv in the -results directory the user chose
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck

	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"namespace", "pod", "job", "node", "gpus", "priority", "phase", "created", "scheduled", "finished"})
	for _, p := range pods {
		_ = w.Write([]string{p.Namespace, p.Name, p.Job, p.Node, strconv.FormatFloat(p.GPUs, 'f', -1, 64),
			strconv.Itoa(p.Priority), p.Phase, ts(p.Created), ts(p.Scheduled), ts(p.Finished)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return f.Close()
}

// YuniKorn 1.5+ marks placeholders with the internal key; older releases use the public one.
func isPlaceholder(pod *corev1.Pod) bool {
	return pod.Annotations["internal.yunikorn.apache.org/placeholder"] == "true" ||
		pod.Annotations["yunikorn.apache.org/placeholder"] == "true"
}
