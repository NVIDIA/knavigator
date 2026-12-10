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
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/eventlog"
	"github.com/NVIDIA/knavigator/pkg/utils"
)

// probeVars are the vars run-mix-probes.yaml needs; it has no default fleet size.
var probeVars = config.Vars{"nodes": "16"}

func varsOf(workflow string) config.Vars {
	if workflow == "run-mix-probes.yaml" {
		return probeVars
	}
	return nil
}

const mixedDir = "../../resources/benchmarks/mixed/"

// mixedTrace reads the SubmitTrace task of a mixed workflow as the engine does.
func mixedTrace(t *testing.T, workflow string, vars config.Vars) *SubmitTraceTask {
	t.Helper()
	w, err := config.NewFromFile(mixedDir+"workflows/"+workflow, vars)
	require.NoError(t, err)
	for _, cfg := range w.Tasks {
		if cfg.Type == TaskSubmitTrace {
			task := &SubmitTraceTask{BaseTask: BaseTask{taskType: cfg.Type, taskID: cfg.ID}}
			require.NoError(t, task.validate(cfg.Params))
			return task
		}
	}
	require.FailNow(t, "no SubmitTrace task", workflow)
	return nil
}

// mixedLabels renders a scheduler's mixed job template for job as SubmitObj does, and returns
// the labels of the job object and of its pod template.
func mixedLabels(t *testing.T, scheduler string, task *SubmitTraceTask, job traceJob) (obj, pod map[string]string) {
	t.Helper()
	reg := &RegisterObjTask{BaseTask: BaseTask{taskType: TaskRegisterObj, taskID: "register"}}
	require.NoError(t, reg.validate(map[string]interface{}{"template": mixedDir + "templates/" + scheduler + "/job.yaml"}))
	params := task.jobParams(job)
	params["_NAME_"] = "job1"
	data, err := utils.ExecTemplate(reg.objTpl[0], params)
	require.NoError(t, err)

	type meta struct {
		Labels map[string]string `json:"labels"`
	}
	type podTemplate struct {
		Metadata meta `json:"metadata"`
	}
	// A Kueue Job has spec.template; a Volcano Job has spec.tasks[].template.
	var o struct {
		Metadata meta `json:"metadata"`
		Spec     struct {
			Template podTemplate `json:"template"`
			Tasks    []struct {
				Template podTemplate `json:"template"`
			} `json:"tasks"`
		} `json:"spec"`
	}
	require.NoError(t, json.Unmarshal(data, &o))
	pod = o.Spec.Template.Metadata.Labels
	if len(o.Spec.Tasks) != 0 {
		pod = o.Spec.Tasks[0].Template.Metadata.Labels
	}
	return o.Metadata.Labels, pod
}

// Each probe job is the only job of its class, submitted at the class's start with the size,
// GPUs, priority and runtime the probe needs, and the mix around it keeps its size.
func TestMixProbesTrace(t *testing.T) {
	task := mixedTrace(t, "run-mix-probes.yaml", probeVars)
	type probeJob struct {
		submit, runtime         float64
		pods, gpus, priority, n int
	}
	want := map[string]probeJob{
		"gang-a": {300, 20, 3, 8, 50, 1},
		"gang-b": {300, 20, 3, 8, 50, 1},
		"low-1":  {420, 30, 1, 8, 50, 1},
		"low-2":  {420, 30, 1, 8, 50, 1},
		"low-3":  {420, 30, 1, 8, 50, 1},
		"low-4":  {420, 30, 1, 8, 50, 1},
		"high":   {422, 30, 1, 8, 500, 1},
	}
	got, perClass := map[string]probeJob{}, map[string]int{}
	for _, j := range generateTrace(task.Classes, task.Seed) {
		perClass[j.Class]++
		if _, ok := want[j.Class]; ok {
			p := got[j.Class]
			got[j.Class] = probeJob{j.Submit, j.Runtime, j.GangSize, j.GPUs, j.Priority, p.n + 1}
		}
	}
	require.Equal(t, want, got)
	require.Equal(t, 150, perClass["inference"])
	require.Equal(t, 20, perClass["training"])

	// The mix asks for about 116 of the fleet's 128 GPUs over 15 minutes, and the last job arrives
	// near the end of them; one whole-node job per node arrives at 280 s for 240 s.
	var gpuSec, last float64
	fill := 0
	for _, j := range generateTrace(task.Classes, task.Seed) {
		switch j.Class {
		case "inference", "training":
			gpuSec += float64(j.GPUs*j.GangSize) * j.Runtime
			last = max(last, j.Submit)
		case "fill":
			require.Equal(t, traceJob{Class: "fill", Submit: 280, Runtime: 240, GPUs: 8, GangSize: 1, Priority: 50},
				traceJob{Class: j.Class, Submit: j.Submit, Runtime: j.Runtime, GPUs: j.GPUs, GangSize: j.GangSize, Priority: j.Priority})
			fill++
		}
	}
	require.Equal(t, 16, fill)

	fill = 0
	for _, j := range generateTrace(mixedTrace(t, "run-mix-probes.yaml", config.Vars{"nodes": "12"}).Classes, task.Seed) {
		if j.Class == "fill" {
			fill++
		}
	}
	require.Equal(t, 12, fill)
	require.InDelta(t, 116, gpuSec/900, 2)
	require.InDelta(t, 900, last, 120)

	require.Equal(t, "register", task.RefTaskID)
	require.Equal(t, map[string]interface{}{
		"gang-a": "gang", "gang-b": "gang",
		"low-1": "priority", "low-2": "priority", "low-3": "priority", "low-4": "priority", "high": "priority",
	}, task.Params["probes"])
	// The digest the e2e runs logged; any change to a class or the seed changes it.
	require.Equal(t, "bea142dcef9d", traceDigest(generateTrace(task.Classes, task.Seed)))

	_, err := config.NewFromFile(mixedDir+"workflows/run-mix-probes.yaml", nil)
	require.ErrorContains(t, err, "no value for nodes", "the probes need the 16-node fleet, so a run without -var nodes stops")
}

// A probe job's pods carry the probe and job labels, and on Kueue its Job does too; every other
// job of the mix carries neither.
func TestMixProbesLabels(t *testing.T) {
	task := mixedTrace(t, "run-mix-probes.yaml", probeVars)
	probes := task.Params["probes"].(map[string]interface{})
	for _, scheduler := range []string{"kueue", "volcano"} {
		labeled := 0
		for _, j := range generateTrace(task.Classes, task.Seed) {
			obj, pod := mixedLabels(t, scheduler, task, j)
			if probe, ok := probes[j.Class]; ok {
				labeledObjects := []map[string]string{pod}
				if scheduler == "kueue" {
					labeledObjects = append(labeledObjects, obj)
				} else {
					// events.jsonl records no Volcano Job, so only its pods are labeled.
					require.NotContains(t, obj, eventlog.ProbeLabel, j.Class)
				}
				for _, labels := range labeledObjects {
					require.Equal(t, probe, labels[eventlog.ProbeLabel], "%s %s", scheduler, j.Class)
					require.Equal(t, j.Class, labels[eventlog.JobLabel], "%s %s", scheduler, j.Class)
				}
				labeled++
				continue
			}
			for _, labels := range []map[string]string{obj, pod} {
				require.NotContains(t, labels, eventlog.ProbeLabel, "%s %s", scheduler, j.Class)
				require.NotContains(t, labels, eventlog.JobLabel, "%s %s", scheduler, j.Class)
			}
		}
		require.Equal(t, len(probes), labeled, scheduler)
	}
}

// Each probe of the mix ends with an EndProbe whose params name its jobs in their roles, with the
// Suite's 5 s grace and the 10 minute timeout the README gives.
func TestMixProbesEnd(t *testing.T) {
	task := mixedTrace(t, "run-mix-probes.yaml", probeVars)
	gangs, sizes := []interface{}{}, map[string]int{}
	var high traceJob
	queued := []interface{}{}
	for _, j := range generateTrace(task.Classes, task.Seed) {
		switch task.Params["probes"].(map[string]interface{})[j.Class] {
		case "gang":
			gangs, sizes[j.Class] = append(gangs, j.Class), j.GangSize
		case "priority":
			if j.Priority > high.Priority {
				high = j
			}
			queued = append(queued, j.Class)
		}
	}
	for i, job := range queued {
		if job == high.Class {
			queued = append(queued[:i], queued[i+1:]...)
			break
		}
	}

	w, err := config.NewFromFile(mixedDir+"workflows/run-mix-probes.yaml", probeVars)
	require.NoError(t, err)
	var ended []string
	for _, cfg := range w.Tasks {
		if cfg.Type != TaskEndProbe {
			continue
		}
		end := &EndProbeTask{BaseTask: BaseTask{taskType: cfg.Type, taskID: cfg.ID}}
		require.NoError(t, end.validate(cfg.Params))
		require.Equal(t, 10*time.Minute, end.Timeout, cfg.ID)
		ended = append(ended, end.Capability)
		switch end.Capability {
		case "gang":
			require.Len(t, end.Params, 3)
			require.ElementsMatch(t, gangs, end.Params["jobs"])
			for _, job := range gangs {
				require.Equal(t, sizes[job.(string)], end.Params["size"], job)
			}
			require.Equal(t, 5, end.Params["grace_sec"])
		case "priority":
			require.Len(t, end.Params, 2)
			require.Equal(t, high.Class, end.Params["high_job"])
			require.ElementsMatch(t, queued, end.Params["queued_jobs"])
		}
	}
	require.Equal(t, []string{"gang", "priority"}, ended)
}

// mixedNameFormat is the nameFormat of a scheduler's mixed job template, from its config workflow.
func mixedNameFormat(t *testing.T, scheduler string) string {
	t.Helper()
	w, err := config.NewFromFile(mixedDir+"workflows/config-"+scheduler+".yaml", nil)
	require.NoError(t, err)
	for _, cfg := range w.Tasks {
		if cfg.ID == "register" {
			format, ok := cfg.Params["nameFormat"].(string)
			require.True(t, ok)
			return format
		}
	}
	require.FailNow(t, "no register task", scheduler)
	return ""
}

// On Kueue a probe Job is named after its class, because an events.jsonl Job line names its job
// by the Job's name and the rules look jobs up by that name. Every other job, and every Volcano
// job, keeps its numbered name.
func TestMixProbesJobNames(t *testing.T) {
	for scheduler, numbered := range map[string]*regexp.Regexp{"kueue": regexp.MustCompile(`^job[0-9]+$`), "volcano": regexp.MustCompile(`^j[0-9]+$`)} {
		format := mixedNameFormat(t, scheduler)
		for _, workflow := range []string{"run-mix-probes.yaml", "run-mixed.yaml"} {
			task := mixedTrace(t, workflow, varsOf(workflow))
			probes, _ := task.Params["probes"].(map[string]interface{})
			named := 0
			for _, j := range generateTrace(task.Classes, task.Seed) {
				names, err := utils.GenerateNames(format, 1, task.jobParams(j))
				require.NoError(t, err)
				if _, ok := probes[j.Class]; ok && scheduler == "kueue" {
					require.Equal(t, j.Class, names[0], scheduler)
					named++
				} else {
					require.Regexp(t, numbered, names[0], "%s %s %s", scheduler, workflow, j.Class)
				}
			}
			if scheduler == "volcano" {
				continue
			}
			require.Equal(t, len(probes), named, "%s %s", scheduler, workflow)
		}
	}
}

// Workflows without params.probes get no probe labels, and on Kueue each job names its account's
// LocalQueue, or team-queue without one.
func TestMixedTracesWithoutProbes(t *testing.T) {
	for _, workflow := range []string{"run-mixed.yaml", "run-burst.yaml"} {
		task := mixedTrace(t, workflow, varsOf(workflow))
		require.NotContains(t, task.Params, "probes")
		jobs := generateTrace(task.Classes, task.Seed)
		for _, scheduler := range []string{"kueue", "volcano"} {
			for _, j := range jobs[:50] {
				obj, pod := mixedLabels(t, scheduler, task, j)
				require.NotContains(t, obj, eventlog.ProbeLabel, "%s %s", workflow, scheduler)
				require.NotContains(t, pod, eventlog.JobLabel, "%s %s", workflow, scheduler)
				if scheduler == "kueue" {
					queue := "team-queue"
					if j.Account != "" {
						queue = j.Account
					}
					require.Equal(t, map[string]string{"kueue.x-k8s.io/queue-name": queue}, obj)
				}
			}
		}
	}
}
