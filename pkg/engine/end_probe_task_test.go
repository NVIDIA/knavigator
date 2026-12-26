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
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/eventlog"
)

func TestEndProbeParams(t *testing.T) {
	testCases := []struct {
		name    string
		params  map[string]interface{}
		err     string
		json    string
		timeout time.Duration
	}{
		{
			name:   "Case 1: No parameters map",
			params: nil,
			err:    "EndProbe/end: must specify capability",
		},
		{
			name:   "Case 2: Capability is not a label value",
			params: map[string]interface{}{"capability": "gang scheduling", "params": map[string]interface{}{}},
			err:    `EndProbe/end: capability "gang scheduling" is not a valid label value: `,
		},
		{
			name:   "Case 3: No params",
			params: map[string]interface{}{"capability": "gang"},
			err:    "EndProbe/end: must specify params",
		},
		{
			name: "Case 4: Valid parameters",
			params: map[string]interface{}{
				"capability": "gang",
				"params":     map[string]interface{}{"jobs": []interface{}{"gang-a", "gang-b"}, "size": 2, "grace_sec": 5},
			},
			json: `{"jobs":["gang-a","gang-b"],"size":2,"grace_sec":5}`,
		},
		{
			name:    "Case 5: Valid parameters with timeout",
			params:  map[string]interface{}{"capability": "gang", "params": map[string]interface{}{}, "timeout": "2m"},
			json:    `{}`,
			timeout: 2 * time.Minute,
		},
		{
			name:   "Case 6: Negative timeout",
			params: map[string]interface{}{"capability": "gang", "params": map[string]interface{}{}, "timeout": "-1s"},
			err:    "EndProbe/end: timeout must not be negative",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			eng, err := New(nil, nil, false)
			require.NoError(t, err)

			runnable, err := eng.GetTask(&config.Task{ID: "end", Type: TaskEndProbe, Params: tc.params})
			if len(tc.err) != 0 {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			task, ok := runnable.(*EndProbeTask)
			require.True(t, ok)
			require.Equal(t, "gang", task.Capability)
			require.JSONEq(t, tc.json, string(task.paramsJSON))
			require.Equal(t, tc.timeout, task.Timeout)
		})
	}
}

// shortSettle makes EndProbe wait d for the rest of the test.
func shortSettle(t *testing.T, d time.Duration) {
	t.Helper()
	old := probeSettle
	probeSettle = d
	t.Cleanup(func() { probeSettle = old })
}

func endProbe(capability string) *config.Task {
	return &config.Task{ID: capability, Type: TaskEndProbe, Params: map[string]interface{}{
		"capability": capability,
		"params":     map[string]interface{}{"jobs": []interface{}{"a"}},
	}}
}

// EndProbe waits the settle time, then records the probe with the time as its window end. The
// engine keeps the probes in the order they ended and rejects a second probe of one capability.
func TestEndProbeExec(t *testing.T) {
	const settle = 10 * time.Millisecond
	shortSettle(t, settle)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)
	ctx := context.Background()

	before := time.Now()
	require.NoError(t, eng.RunTask(ctx, endProbe("gang")))
	require.GreaterOrEqual(t, time.Since(before), settle)
	require.NoError(t, eng.RunTask(ctx, endProbe("gang-control")))

	probes := eng.Probes()
	require.Len(t, probes, 2)
	require.Equal(t, "gang", probes[0].Capability)
	require.Equal(t, "gang-control", probes[1].Capability)
	require.JSONEq(t, `{"jobs":["a"]}`, string(probes[0].Params))
	require.False(t, probes[0].WindowEnd.Before(before.Add(settle)), "the window ends after the settle time")
	require.False(t, probes[1].WindowEnd.Before(probes[0].WindowEnd))
	require.Equal(t, time.UTC, probes[0].WindowEnd.Location())

	require.EqualError(t, eng.RunTask(ctx, endProbe("gang")), `EndProbe/gang: probe "gang" already ended in this run`)
	require.Len(t, eng.Probes(), 2)
}

// A second probe of a capability fails when the engine builds the task, so it does not wait for its
// Jobs first.
func TestEndProbeDuplicateFailsBeforeWait(t *testing.T) {
	shortSettle(t, time.Millisecond)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)
	require.NoError(t, eng.RunTask(context.Background(), endProbe("gang")))

	again := endProbe("gang")
	again.Params["timeout"] = "1m"
	_, err = eng.GetTask(again)
	require.EqualError(t, err, `EndProbe/gang: probe "gang" already ended in this run`)
	require.Len(t, eng.Probes(), 1)
}

// A run stopped during the settle time records no probe.
func TestEndProbeStopped(t *testing.T) {
	shortSettle(t, time.Minute)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, eng.RunTask(ctx, endProbe("gang")), context.Canceled)
	require.Empty(t, eng.Probes())
}

// Reset ends the run, so a later run on the same engine, such as the next request to the server,
// can end the same capability again.
func TestEndProbeAfterReset(t *testing.T) {
	shortSettle(t, time.Millisecond)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)
	workflow := &config.Workflow{Name: "probe", Tasks: []*config.Task{endProbe("gang")}}

	require.NoError(t, Run(context.Background(), eng, workflow))
	require.Empty(t, eng.Probes())
	require.NoError(t, Run(context.Background(), eng, workflow))
}

// shortPoll makes EndProbe list the Jobs of a probe every millisecond for the rest of the test.
func shortPoll(t *testing.T) {
	t.Helper()
	old := probePoll
	probePoll = time.Millisecond
	t.Cleanup(func() { probePoll = old })
}

// probeJob is a Job with the probe label of capability, or with no labels when capability is empty.
func probeJob(name, capability string, final batchv1.JobConditionType) *batchv1.Job {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}
	if capability != "" {
		job.Labels = map[string]string{eventlog.ProbeLabel: capability}
	}
	if final != "" {
		job.Status.Conditions = []batchv1.JobCondition{{Type: final, Status: corev1.ConditionTrue}}
	}
	return job
}

func timedEndProbe(t *testing.T, client *fake.Clientset, probes ProbeAdder, timeout string) *EndProbeTask {
	t.Helper()
	cfg := endProbe("gang")
	cfg.Params["timeout"] = timeout
	task, err := newEndProbeTask(client, probes, cfg)
	require.NoError(t, err)
	return task
}

// With a timeout, EndProbe waits until each Job of the probe is Complete or Failed, and only then
// closes the window. Jobs of other probes do not matter.
func TestEndProbeWaitsForJobs(t *testing.T) {
	shortSettle(t, time.Millisecond)
	shortPoll(t)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)
	client := fake.NewSimpleClientset(
		probeJob("gang-a", "gang", batchv1.JobComplete),
		probeJob("gang-b", "gang", ""),
		probeJob("gang-c", "gang", batchv1.JobFailed),
		probeJob("other", "priority", ""),
		probeJob("unlabeled", "", ""),
	)
	task := timedEndProbe(t, client, eng, "1m")

	done := make(chan error, 1)
	go func() { done <- task.Exec(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("EndProbe returned while gang-b runs: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	finished := time.Now()
	_, err = client.BatchV1().Jobs("default").UpdateStatus(context.Background(), probeJob("gang-b", "gang", batchv1.JobComplete), metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, <-done)
	probes := eng.Probes()
	require.Len(t, probes, 1)
	require.False(t, probes[0].WindowEnd.Before(finished), "the window ends after the last Job finished")
}

// When the timeout passes, EndProbe records the probe anyway, because a Job that did not finish is
// evidence for the verdict. A probe with no Jobs, or whose Jobs cannot be listed, waits the whole
// timeout.
func TestEndProbeTimeout(t *testing.T) {
	shortSettle(t, time.Millisecond)
	shortPoll(t)
	forbidden := fake.NewSimpleClientset(probeJob("gang-a", "gang", batchv1.JobComplete))
	forbidden.PrependReactor("list", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("jobs is forbidden")
	})
	for name, client := range map[string]*fake.Clientset{
		"a Job that does not finish": fake.NewSimpleClientset(probeJob("gang-a", "gang", "")),
		"no Jobs":                    fake.NewSimpleClientset(probeJob("other", "priority", batchv1.JobComplete)),
		"Jobs cannot be listed":      forbidden,
	} {
		t.Run(name, func(t *testing.T) {
			eng, err := New(nil, nil, false)
			require.NoError(t, err)
			task := timedEndProbe(t, client, eng, "50ms")

			start := time.Now()
			require.NoError(t, task.Exec(context.Background()))
			require.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond)
			require.Len(t, eng.Probes(), 1)
		})
	}
}

// When the timeout passes, EndProbe logs one structured line: an error with the List error when no
// List succeeded, an info line otherwise.
func TestEndProbeTimeoutLogs(t *testing.T) {
	shortSettle(t, time.Millisecond)
	shortPoll(t)
	forbidden := fake.NewSimpleClientset()
	forbidden.PrependReactor("list", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("jobs is forbidden")
	})
	for name, tc := range map[string]struct {
		client *fake.Clientset
		line   string
	}{
		"a Job that does not finish": {
			client: fake.NewSimpleClientset(probeJob("gang-a", "gang", "")),
			line:   `(?m)^I.*"Probe Jobs did not finish" taskID="[^"]+" capability="gang" timeout="50ms"$`,
		},
		"Jobs cannot be listed": {
			client: forbidden,
			line:   `(?m)^E.*"Probe Jobs did not finish: cannot list Jobs" err="jobs is forbidden" taskID="[^"]+" capability="gang" timeout="50ms"$`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLog(t)
			eng, err := New(nil, nil, false)
			require.NoError(t, err)
			task := timedEndProbe(t, tc.client, eng, "50ms")

			require.NoError(t, task.Exec(context.Background()))
			log.Flush()
			require.Regexp(t, tc.line, logs.String())
		})
	}
}

// A run stopped while EndProbe waits for the Jobs records no probe.
func TestEndProbeStoppedWhileWaiting(t *testing.T) {
	shortPoll(t)
	eng, err := New(nil, nil, false)
	require.NoError(t, err)
	task := timedEndProbe(t, fake.NewSimpleClientset(probeJob("gang-a", "gang", "")), eng, "1m")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, task.Exec(ctx), context.DeadlineExceeded)
	require.Empty(t, eng.Probes())
}

// syncBuffer is a bytes.Buffer that klog and the test can use at the same time.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLog sends klog output to a buffer until the test ends.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	out := &syncBuffer{}
	log.LogToStderr(false)
	log.SetOutput(out)
	t.Cleanup(func() {
		log.Flush()
		log.SetOutput(os.Stderr)
		log.LogToStderr(true)
	})
	return out
}
