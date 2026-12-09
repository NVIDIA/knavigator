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
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/eventlog"
)

// probeSettle is how long EndProbe waits before it closes the evidence window. The results watch
// sees changes some time after they happen, so the change that ended a probe must reach it first.
// The Scheduling Capabilities Suite waits the same time. It is a variable so that tests can shorten it.
var probeSettle = 2 * time.Second

// probePoll is how often EndProbe lists the Jobs of the probe while it waits for them. It is a
// variable so that tests can shorten it.
var probePoll = time.Second

// EndProbeTask closes the evidence window of a capability probe. With a timeout, it first waits until
// the Jobs of the probe finish. Then it waits probeSettle and records the probe with the time as its
// window end.
type EndProbeTask struct {
	BaseTask
	endProbeTaskParams

	paramsJSON json.RawMessage
	client     kubernetes.Interface
	probes     ProbeAdder
}

type endProbeTaskParams struct {
	Capability string                 `yaml:"capability"`
	Params     map[string]interface{} `yaml:"params"`
	// Timeout is the longest time to wait for the Jobs of the probe to finish. Zero means no wait.
	Timeout time.Duration `yaml:"timeout"`
}

func newEndProbeTask(client kubernetes.Interface, probes ProbeAdder, cfg *config.Task) (*EndProbeTask, error) {
	task := &EndProbeTask{
		BaseTask: BaseTask{
			taskType: TaskEndProbe,
			taskID:   cfg.ID,
		},
		client: client,
		probes: probes,
	}

	if err := task.validate(cfg.Params); err != nil {
		return nil, err
	}

	return task, nil
}

// validate initializes and validates parameters for EndProbeTask
func (task *EndProbeTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.endProbeTaskParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}

	if len(task.Capability) == 0 {
		return fmt.Errorf("%s: must specify capability", task.ID())
	}
	// The verdict finds a probe's events by the probe label, so the name must be a valid label value.
	if errs := validation.IsValidLabelValue(task.Capability); len(errs) != 0 {
		return fmt.Errorf("%s: capability %q is not a valid label value: %s", task.ID(), task.Capability, strings.Join(errs, "; "))
	}
	if task.Params == nil {
		return fmt.Errorf("%s: must specify params", task.ID())
	}
	if task.paramsJSON, err = json.Marshal(task.Params); err != nil {
		return fmt.Errorf("%s: params cannot be written as JSON: %w", task.ID(), err)
	}
	if task.Timeout < 0 {
		return fmt.Errorf("%s: timeout must not be negative", task.ID())
	}

	return nil
}

// Exec implements Runnable interface
func (task *EndProbeTask) Exec(ctx context.Context) error {
	if task.Timeout > 0 {
		if err := task.waitJobs(ctx); err != nil {
			return err
		}
	}

	t := time.NewTimer(probeSettle)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
	}

	probe := Probe{Capability: task.Capability, Params: task.paramsJSON, WindowEnd: time.Now().UTC().Round(0)}
	if err := task.probes.AddProbe(probe); err != nil {
		return fmt.Errorf("%s: %w", task.ID(), err)
	}
	return nil
}

// waitJobs waits until the probe has Jobs and each of them has finished, or until the timeout passes.
// A timeout is not an error: a job that did not finish is evidence for the verdict, as in the Suite.
// It finds the Jobs by the probe label, in all namespaces.
func (task *EndProbeTask) waitJobs(ctx context.Context) error {
	opts := metav1.ListOptions{LabelSelector: eventlog.ProbeLabel + "=" + task.Capability}
	// listErr is the last error of List. It explains the timeout only when no List succeeded, because
	// the last List can also fail just because the timeout is near.
	var listErr error
	listed := false
	err := wait.PollUntilContextTimeout(ctx, probePoll, task.Timeout, true, func(ctx context.Context) (bool, error) {
		jobs, err := task.client.BatchV1().Jobs("").List(ctx, opts)
		if err != nil {
			listErr = err
			return false, nil
		}
		listed = true
		if len(jobs.Items) == 0 {
			return false, nil
		}
		for i := range jobs.Items {
			if !jobFinished(&jobs.Items[i]) {
				return false, nil
			}
		}
		return true, nil
	})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !listed && listErr != nil {
		log.ErrorS(listErr, "Probe Jobs did not finish: cannot list Jobs", "taskID", task.ID(), "capability", task.Capability, "timeout", task.Timeout)
	} else {
		log.InfoS("Probe Jobs did not finish", "taskID", task.ID(), "capability", task.Capability, "timeout", task.Timeout)
	}
	return nil
}

// jobFinished reports whether the Job has its final condition, Complete or Failed.
func jobFinished(job *batchv1.Job) bool {
	for _, c := range job.Status.Conditions {
		if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
