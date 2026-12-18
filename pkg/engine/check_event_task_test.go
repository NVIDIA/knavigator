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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/NVIDIA/knavigator/pkg/config"
)

func TestCheckEventParams(t *testing.T) {
	testCases := []struct {
		name      string
		params    map[string]interface{}
		refTaskID string
		err       string
	}{
		{
			name:   "missing refTaskId",
			params: map[string]interface{}{"message": "quota"},
			err:    "CheckEvent/check: missing parameter 'refTaskId'",
		},
		{
			name:   "missing message",
			params: map[string]interface{}{"refTaskId": "job"},
			err:    "CheckEvent/check: missing parameter 'message'",
		},
		{
			name:   "invalid message",
			params: map[string]interface{}{"refTaskId": "job", "message": "("},
			err:    "CheckEvent/check: failed to compile regexp '(': error parsing regexp: missing closing ): `(`",
		},
		{
			name:   "negative timeout",
			params: map[string]interface{}{"refTaskId": "job", "message": "quota", "timeout": "-1s"},
			err:    "CheckEvent/check: timeout must not be negative",
		},
		{
			name:   "unreferenced task",
			params: map[string]interface{}{"refTaskId": "job", "message": "quota"},
			err:    "CheckEvent/check: unreferenced task ID job",
		},
		{
			name:      "valid",
			params:    map[string]interface{}{"refTaskId": "job", "message": "quota", "timeout": "1m"},
			refTaskID: "job",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			eng, err := New(nil, nil, true)
			require.NoError(t, err)
			if len(tc.refTaskID) != 0 {
				eng.objInfoMap[tc.refTaskID] = nil
			}
			task, err := eng.GetTask(&config.Task{ID: "check", Type: TaskCheckEvent, Params: tc.params})
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, time.Minute, task.(*CheckEventTask).Timeout)
		})
	}
}

// submitted is when the objects that checkEvent checks were submitted.
var submitted = time.Date(2026, 1, 1, 0, 0, 10, 500_000_000, time.UTC)

// event returns an event that occurred a second after submitted.
func event(ns, kind, name, message string) *corev1.Event {
	return eventAt(ns, kind, name, message, metav1.NewTime(submitted.Add(time.Second)))
}

func eventAt(ns, kind, name, message string, last metav1.Time) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name + "." + kind, Namespace: ns},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: name, Namespace: ns},
		Message:        message,
		LastTimestamp:  last,
	}
}

func warning(ev *corev1.Event) *corev1.Event {
	ev.Type = corev1.EventTypeWarning
	return ev
}

// checkEvent returns a CheckEvent task for the objects of task "job": Job "big" in namespace "test",
// submitted at submitted.
func checkEvent(t *testing.T, client *fake.Clientset, timeout string) *CheckEventTask {
	t.Helper()
	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	info := NewObjInfo([]string{"big"}, "test", nil, 1)
	info.Submitted = submitted
	require.NoError(t, eng.SetObjInfo("job", info))
	params := map[string]interface{}{"refTaskId": "job", "message": `\b(quota|queue)\b`}
	if len(timeout) != 0 {
		params["timeout"] = timeout
	}
	task, err := newCheckEventTask(client, eng, &config.Task{ID: "check", Type: TaskCheckEvent, Params: params})
	require.NoError(t, err)
	return task
}

func TestCheckEventExec(t *testing.T) {
	testCases := []struct {
		name   string
		events []runtime.Object
		err    string
	}{
		{
			name:   "event about the object",
			events: []runtime.Object{event("test", "Job", "big", "exceeded quota: gpu-limit")},
		},
		{
			name:   "event about a pod of the object",
			events: []runtime.Object{event("test", "Pod", "big-x7k2p", "does not fit in queue 'root.gpu-limit'")},
		},
		{
			name:   "event about another object that the object creates",
			events: []runtime.Object{event("test", "PodGroup", "big-39cabe02", "queue resource quota insufficient")},
		},
		{
			name: "message does not match",
			events: []runtime.Object{
				event("test", "Pod", "big-x7k2p", "big-x7k2p is queued and waiting for allocation"),
			},
			err: `CheckEvent/check: no event about the objects of job matches "\\b(quota|queue)\\b"; one of them says "big-x7k2p is queued and waiting for allocation"`,
		},
		{
			name: "error shows a Warning event",
			events: []runtime.Object{
				warning(event("test", "Pod", "big-x7k2p", "0/2 nodes are available: 2 Insufficient nvidia.com/gpu")),
				event("test", "Job", "big", "Created pod: big-x7k2p"),
			},
			err: `CheckEvent/check: no event about the objects of job matches "\\b(quota|queue)\\b"; one of them says "0/2 nodes are available: 2 Insufficient nvidia.com/gpu"`,
		},
		{
			name: "event in the second of the submission, with whole seconds",
			events: []runtime.Object{
				eventAt("test", "Job", "big", "exceeded quota: gpu-limit", metav1.NewTime(submitted.Truncate(time.Second))),
			},
		},
		{
			name: "event from before the submission",
			events: []runtime.Object{
				eventAt("test", "Job", "big", "exceeded quota: gpu-limit", metav1.NewTime(submitted.Add(-time.Minute))),
			},
			err: "CheckEvent/check: no event about the objects of job",
		},
		{
			name: "events.k8s.io event with the time in its series",
			events: []runtime.Object{func() *corev1.Event {
				ev := eventAt("test", "Pod", "big-x7k2p", "does not fit in queue 'root.gpu-limit'", metav1.Time{})
				ev.EventTime = metav1.NewMicroTime(submitted.Add(-time.Minute))
				ev.Series = &corev1.EventSeries{Count: 2, LastObservedTime: metav1.NewMicroTime(submitted.Add(time.Second))}
				return ev
			}()},
		},
		{
			name: "event about another object",
			events: []runtime.Object{
				event("test", "Job", "other", "exceeded quota: gpu-limit"),
				event("test", "Job", "bigger", "exceeded quota: gpu-limit"),
				event("other", "Job", "big", "exceeded quota: gpu-limit"),
			},
			err: "CheckEvent/check: no event about the objects of job",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			task := checkEvent(t, fake.NewSimpleClientset(tc.events...), "")
			err := task.Exec(context.Background())
			if len(tc.err) != 0 {
				require.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func shortEventPoll(t *testing.T) {
	t.Helper()
	old := eventPoll
	eventPoll = 10 * time.Millisecond
	t.Cleanup(func() { eventPoll = old })
}

// failLists makes the first n event lists of the client fail.
func failLists(client *fake.Clientset, n int) {
	client.PrependReactor("list", "events", func(k8stesting.Action) (bool, runtime.Object, error) {
		if n == 0 {
			return false, nil, nil
		}
		n--
		return true, nil, errors.New("connection refused")
	})
}

// With a timeout, CheckEvent waits for an event that comes after it starts.
func TestCheckEventWaits(t *testing.T) {
	shortEventPoll(t)
	client := fake.NewSimpleClientset()
	task := checkEvent(t, client, "1m")

	go func() {
		time.Sleep(50 * time.Millisecond)
		_, _ = client.CoreV1().Events("test").Create(context.Background(), event("test", "Job", "big", "exceeded quota: gpu-limit"), metav1.CreateOptions{})
	}()
	require.NoError(t, task.Exec(context.Background()))
}

// While it waits, CheckEvent lists again after a failed list.
func TestCheckEventRetriesList(t *testing.T) {
	shortEventPoll(t)
	client := fake.NewSimpleClientset(event("test", "Job", "big", "exceeded quota: gpu-limit"))
	failLists(client, 2)
	require.NoError(t, checkEvent(t, client, "1m").Exec(context.Background()))
}

func TestCheckEventListFails(t *testing.T) {
	shortEventPoll(t)
	for name, timeout := range map[string]string{"once": "", "with a timeout": "50ms"} {
		t.Run(name, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			failLists(client, -1)
			require.EqualError(t, checkEvent(t, client, timeout).Exec(context.Background()), "CheckEvent/check: failed to list events: connection refused")
		})
	}
}

func TestCheckEventTimeout(t *testing.T) {
	shortEventPoll(t)
	task := checkEvent(t, fake.NewSimpleClientset(), "50ms")
	require.EqualError(t, task.Exec(context.Background()), "CheckEvent/check: no event about the objects of job")
}

func TestCheckEventStopped(t *testing.T) {
	shortEventPoll(t)
	task := checkEvent(t, fake.NewSimpleClientset(), "1m")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, task.Exec(ctx), context.Canceled)
}
