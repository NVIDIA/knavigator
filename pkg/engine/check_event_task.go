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
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// eventPoll is how often CheckEvent lists events while it waits. It is a variable so that tests can
// shorten it.
var eventPoll = time.Second

// CheckEventTask checks that an event about the objects of a SubmitObj task, or about the objects that
// they create, such as their pods, has a message that matches a regular expression. It shows what a user sees when a workload does not run,
// for example why a scheduler holds it.
type CheckEventTask struct {
	BaseTask
	checkEventTaskParams

	message  *regexp.Regexp
	client   kubernetes.Interface
	accessor ObjInfoAccessor
}

type checkEventTaskParams struct {
	RefTaskID string `yaml:"refTaskId"`
	// Message is the regular expression that the message of the event must match.
	Message string `yaml:"message"`
	// Timeout is the longest time to wait for the event. Zero means check once.
	Timeout time.Duration `yaml:"timeout"`
}

func newCheckEventTask(client kubernetes.Interface, accessor ObjInfoAccessor, cfg *config.Task) (*CheckEventTask, error) {
	task := &CheckEventTask{
		BaseTask: BaseTask{
			taskType: cfg.Type,
			taskID:   cfg.ID,
		},
		client:   client,
		accessor: accessor,
	}

	if err := task.validate(cfg.Params); err != nil {
		return nil, err
	}

	return task, nil
}

// validate initializes and validates parameters for CheckEventTask
func (task *CheckEventTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.checkEventTaskParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}

	if len(task.RefTaskID) == 0 {
		return fmt.Errorf("%s: missing parameter 'refTaskId'", task.ID())
	}
	if len(task.Message) == 0 {
		return fmt.Errorf("%s: missing parameter 'message'", task.ID())
	}
	if task.message, err = regexp.Compile(task.Message); err != nil {
		return fmt.Errorf("%s: failed to compile regexp '%s': %w", task.ID(), task.Message, err)
	}
	if task.Timeout < 0 {
		return fmt.Errorf("%s: timeout must not be negative", task.ID())
	}

	return nil
}

// Exec implements Runnable interface
func (task *CheckEventTask) Exec(ctx context.Context) error {
	info, err := task.accessor.GetObjInfo(task.RefTaskID)
	if err != nil {
		return err
	}
	// Controllers name the objects that they create after their owner, such as the pods of a Job or
	// the PodGroup of a Volcano Job, so a name that starts with "<name>-" is about the object too.
	about := func(name string) bool {
		return slices.ContainsFunc(info.Names, func(n string) bool { return name == n || strings.HasPrefix(name, n+"-") })
	}

	// seen is a message about the objects that does not match, from a Warning event if there is one.
	// A failure shows it, so that the user sees what the objects got instead.
	var seen string
	// listErr is the last error of List. A failure shows it only when no List succeeded, because the
	// last List can also fail just because the timeout is near.
	var listErr error
	listed := false
	found := func(ctx context.Context) (bool, error) {
		events, err := task.client.CoreV1().Events(info.Namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			listErr = err
			return false, nil
		}
		listed = true
		for _, ev := range events.Items {
			// An earlier run can leave events about objects of the same names. Event times can have
			// whole seconds, so an event from the second of the submission still counts.
			if !about(ev.InvolvedObject.Name) || eventTime(&ev).Before(info.Submitted.Truncate(time.Second)) {
				continue
			}
			if task.message.MatchString(ev.Message) {
				return true, nil
			}
			if len(seen) == 0 || ev.Type == corev1.EventTypeWarning {
				seen = ev.Message
			}
		}
		return false, nil
	}

	if task.Timeout == 0 {
		if ok, _ := found(ctx); ok {
			return nil
		}
	} else {
		if err := wait.PollUntilContextTimeout(ctx, eventPoll, task.Timeout, true, found); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	switch {
	case !listed:
		return fmt.Errorf("%s: failed to list events: %w", task.ID(), listErr)
	case len(seen) == 0:
		return fmt.Errorf("%s: no event about the objects of %s", task.ID(), task.RefTaskID)
	default:
		return fmt.Errorf("%s: no event about the objects of %s matches %q; one of them says %q", task.ID(), task.RefTaskID, task.Message, seen)
	}
}

// eventTime is the last time the event occurred. Events from events.k8s.io/v1 keep repeats in
// Series and may leave the legacy timestamps zero.
func eventTime(ev *corev1.Event) time.Time {
	switch {
	case ev.Series != nil:
		return ev.Series.LastObservedTime.Time
	case !ev.LastTimestamp.IsZero():
		return ev.LastTimestamp.Time
	case !ev.EventTime.IsZero():
		return ev.EventTime.Time
	}
	return ev.CreationTimestamp.Time
}
