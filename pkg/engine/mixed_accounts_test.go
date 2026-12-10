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
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// mixedKueue is what the mixed trace's Kueue workflows render.
type mixedKueue struct {
	params    map[string]map[string]interface{} // task ID -> its params
	flavor    string
	cohorts   map[string]interface{}
	clusterQs map[string]interface{}
	localQs   map[string]string
	configure *ConfigureTask
	weights   map[string]float64
	jobQueue  map[string]map[string]bool // account, "" for none -> the LocalQueues its Jobs name
	// otherQueue is the LocalQueue named by a job whose account is none of the three.
	otherQueue string
}

func renderMixedKueue(t *testing.T, configFile, trace string, vars config.Vars) mixedKueue {
	t.Helper()
	workflows, err := config.NewFromPaths(
		"resources/benchmarks/mixed/workflows/{config-nodes.yaml,"+configFile+",run-"+trace+".yaml}", vars)
	require.NoError(t, err)
	eng, err := New(nil, nil, true)
	require.NoError(t, err)
	r := mixedKueue{
		params: map[string]map[string]interface{}{}, cohorts: map[string]interface{}{},
		clusterQs: map[string]interface{}{}, localQs: map[string]string{}, jobQueue: map[string]map[string]bool{},
	}
	render := func(id, ref string, params map[string]interface{}) *GenericObject {
		reg, err := eng.GetObjType(ref)
		require.NoError(t, err, id)
		task := &SubmitObjTask{BaseTask: BaseTask{taskID: id},
			submitObjTaskParams: submitObjTaskParams{RefTaskID: ref, Count: 1, Params: params}}
		objs, _, _, _, err := task.getGenericObjects(reg)
		require.NoError(t, err, id)
		return objs[0][0]
	}
	for _, workflow := range workflows {
		for _, cfg := range workflow.Tasks {
			r.params[cfg.ID] = cfg.Params
			runnable, err := eng.GetTask(cfg)
			require.NoError(t, err, cfg.ID)
			switch task := runnable.(type) {
			case *RegisterObjTask:
				require.NoError(t, eng.SetObjType(task.taskID, &task.RegisterObjParams))
			case *SubmitObjTask:
				obj := render(task.taskID, task.RefTaskID, task.Params)
				spec, _ := obj.Spec.(map[string]interface{})
				switch obj.Kind {
				case "ResourceFlavor":
					r.flavor = obj.Metadata.Name
				case "Cohort":
					r.cohorts[obj.Metadata.Name] = spec
				case "ClusterQueue":
					r.clusterQs[obj.Metadata.Name] = spec
				case "LocalQueue":
					r.localQs[obj.Metadata.Name] = obj.Metadata.Namespace + "/" + fmt.Sprint(spec["clusterQueue"])
				}
			case *ConfigureTask:
				r.configure = task
			case *SubmitTraceTask:
				r.weights = task.FairShareWeights
				_, jobs := task.source()
				require.NotEmpty(t, jobs)
				for i, job := range jobs {
					if r.jobQueue[job.Account] == nil {
						r.jobQueue[job.Account] = map[string]bool{}
					}
					obj := render(fmt.Sprint(task.taskID, i), task.RefTaskID, task.jobParams(job))
					r.jobQueue[job.Account][*obj.Metadata.Labels["kueue.x-k8s.io/queue-name"]] = true
				}
				other := task.jobParams(jobs[0])
				other["account"] = "tenant-1"
				r.otherQueue = *render("other", task.RefTaskID, other).Metadata.Labels["kueue.x-k8s.io/queue-name"]
			}
		}
	}
	return r
}

// quotaSpec is a Kueue resource group of one flavor with these nominal quotas.
func quotaSpec(flavor string, cpu, memory, pods, gpu interface{}) []interface{} {
	var resources []interface{}
	for _, q := range []struct {
		name  string
		quota interface{}
	}{{"cpu", cpu}, {"memory", memory}, {"pods", pods}, {"nvidia.com/gpu", gpu}} {
		resources = append(resources, map[string]interface{}{"name": q.name, "nominalQuota": q.quota})
	}
	return []interface{}{map[string]interface{}{
		"coveredResources": []interface{}{"cpu", "memory", "pods", "nvidia.com/gpu"},
		"flavors":          []interface{}{map[string]interface{}{"name": flavor, "resources": resources}},
	}}
}

// TestMixedAccountQueues renders the mixed trace's Kueue workflows without a cluster and checks
// where each job is queued, with one queue and with QUEUES=account.
func TestMixedAccountQueues(t *testing.T) {
	t.Chdir("../..")
	accounts := []string{"inference", "research", "trading"}
	fairSharing := "\nfairSharing:\n  preemptionStrategies: [LessThanOrEqualToFinalShare, LessThanInitialShare]\n"

	for name, tc := range map[string]struct {
		vars    config.Vars
		weights map[string]float64
		gpus    int
	}{
		"default weights": {weights: map[string]float64{"inference": 1, "research": 1, "trading": 1}, gpus: 512},
		"weights and quota set": {
			vars:    config.Vars{"inferenceWeight": "3", "researchWeight": "2", "tradingWeight": "0.5", "gpuQuota": "384"},
			weights: map[string]float64{"inference": 3, "research": 2, "trading": 0.5}, gpus: 384,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Without QUEUES=account, the account LocalQueues all feed the one queue, which has no cohort.
			team := renderMixedKueue(t, "config-kueue.yaml", "mixed", tc.vars)
			require.Empty(t, team.cohorts)
			require.Equal(t, []string{"team"}, slices.Sorted(maps.Keys(team.clusterQs)))
			require.Equal(t, map[string]string{
				"team-queue": "default/team", "inference": "default/team", "research": "default/team", "trading": "default/team",
			}, team.localQs)
			require.NotContains(t, team.configure.ConfigMaps[0].Data["controller_manager_config.yaml"], "fairSharing")

			r := renderMixedKueue(t, "config-kueue-accounts.yaml", "mixed", tc.vars)
			require.Equal(t, tc.weights, r.weights)

			// The Cohort holds the whole quota and the queues none, so every admission borrows.
			require.Equal(t, map[string]interface{}{"mixed": map[string]interface{}{
				"resourceGroups": quotaSpec(r.flavor, 64, "160Gi", 1024, tc.gpus),
			}}, r.cohorts)
			require.Equal(t, accounts, slices.Sorted(maps.Keys(r.clusterQs)))
			for _, a := range accounts {
				require.Equal(t, map[string]interface{}{
					"namespaceSelector": map[string]interface{}{},
					"cohortName":        "mixed",
					"fairSharing":       map[string]interface{}{"weight": fmt.Sprint(tc.weights[a])},
					"resourceGroups":    quotaSpec(r.flavor, 0, 0, 0, 0),
					"preemption":        map[string]interface{}{"reclaimWithinCohort": "LowerPriority", "withinClusterQueue": "LowerPriority"},
				}, r.clusterQs[a], a)
				require.Equal(t, "default/"+a, r.localQs[a])
			}
			require.Len(t, r.localQs, len(accounts))

			// Apart from the queues and turning on fair sharing, the two modes set up Kueue the same way.
			manager := r.configure.ConfigMaps[0].Data["controller_manager_config.yaml"]
			require.Contains(t, manager, fairSharing)
			r.configure.ConfigMaps[0].Data["controller_manager_config.yaml"] = strings.Replace(manager, fairSharing, "\n", 1)
			require.Equal(t, team.configure, r.configure)
			shared := 0
			for id, params := range r.params {
				if _, ok := team.params[id]; ok && !strings.HasSuffix(id, "-local-queue") && id != "configure" {
					require.Equal(t, team.params[id], params, id)
					shared++
				}
			}
			require.Greater(t, shared, 3)
			// A rerun reuses what is already there, as the one-queue setup does.
			for _, m := range []mixedKueue{team, r} {
				for id, params := range m.params {
					if strings.HasPrefix(id, "create-") {
						require.Equal(t, true, params["canExist"], id)
					}
				}
			}

			// In both modes, every job of the trace names its account's LocalQueue.
			for _, m := range []mixedKueue{team, r} {
				require.Equal(t, accounts, slices.Sorted(maps.Keys(m.jobQueue)))
				for a, queues := range m.jobQueue {
					require.Equal(t, map[string]bool{a: true}, queues, a)
				}
			}
		})
	}

	// burst has classes without an account, and another trace may have other accounts; their jobs
	// go to team-queue.
	burst := renderMixedKueue(t, "config-kueue.yaml", "burst", nil)
	require.Equal(t, "team-queue", burst.otherQueue)
	require.Equal(t, map[string]map[string]bool{
		"": {"team-queue": true}, "inference": {"inference": true}, "research": {"research": true}, "trading": {"trading": true},
	}, burst.jobQueue)
}
