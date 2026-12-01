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
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// TestTopologyShapesWorkflows loads each topology-shapes run as its script does and builds every
// task without a cluster: templates render, each job asks for a level of the shape's Topology, and
// each CheckPod node label names nodes the shape creates.
func TestTopologyShapesWorkflows(t *testing.T) {
	const (
		block = "cloud.provider.com/topology-block"
		rack  = "cloud.provider.com/topology-rack"
		nvl   = "cloud.provider.com/topology-nvlink-domain"
		host  = "kubernetes.io/hostname"
	)
	shapes := map[string]struct {
		levels []string
		// pending is the pod count of the job that must wait; 0 for none.
		pending int
	}{
		"three-level": {levels: []string{block, rack, host}, pending: 17},
		"uneven":      {levels: []string{rack, host}},
		"nvl72":       {levels: []string{block, nvl, host}, pending: 38},
	}

	// The workflows name their templates relative to the repository root.
	t.Chdir("../..")
	const scheduler = "kueue"
	for name, shape := range shapes {
		t.Run(scheduler+"/"+name, func(t *testing.T) {
			files := fmt.Sprintf("config-nodes-%s.yaml,config-%s.yaml,run-%s.yaml",
				name, scheduler, name)
			vars := config.Vars{"levels": strings.Join(shape.levels, ",")}
			if shape.pending > 0 {
				files += ",check-pending-" + scheduler + ".yaml"
			}
			dir := "resources/benchmarks/topology-shapes/workflows/"
			workflows, err := config.NewFromPaths(dir+"{"+files+"}", vars)
			require.NoError(t, err)

			eng, err := New(nil, nil, true)
			require.NoError(t, err)
			var nodes []virtualNode
			var checks []*CheckPodTask
			jobs := 0
			for _, workflow := range workflows {
				for _, cfg := range workflow.Tasks {
					runnable, err := eng.GetTask(cfg)
					require.NoError(t, err, cfg.ID)
					switch task := runnable.(type) {
					case *RegisterObjTask:
						require.NoError(t, eng.SetObjType(task.taskID, &task.RegisterObjParams))
					case *SubmitObjTask:
						reg, err := eng.GetObjType(task.RefTaskID)
						require.NoError(t, err)
						objs, names, podCount, podRegexp, err := task.getGenericObjects(reg)
						require.NoError(t, err, cfg.ID)
						if levels, ok := task.Params["levels"]; ok {
							require.Equal(t, shape.levels, toStrings(levels), cfg.ID)
						}
						for _, obj := range objs[0] {
							if obj.Kind == "Job" {
								jobs++
								// The job that must wait declares no pods, so -results does not wait for it.
								if task.RefTaskID == "register-pending" {
									require.Zero(t, podCount, cfg.ID)
									require.Equal(t, shape.pending, task.Params["replicas"], cfg.ID)
								} else {
									require.Equal(t, task.Params["replicas"], podCount, cfg.ID)
								}
								for _, level := range jobLevels(obj) {
									require.Contains(t, shape.levels, level, cfg.ID)
								}
							}
						}
						info := NewObjInfo(names, objs[0][0].Metadata.Namespace, nil, podCount, podRegexp...)
						require.NoError(t, eng.SetObjInfo(task.taskID, info))
					case *ConfigureTask:
						nodes = append(nodes, task.Nodes...)
					case *CheckPodTask:
						checks = append(checks, task)
					}
				}
			}
			require.NotZero(t, jobs)
			for _, check := range checks {
				if len(check.NodeLabels) == 0 {
					continue
				}
				require.True(t, slices.ContainsFunc(nodes, func(node virtualNode) bool {
					for key, val := range check.NodeLabels {
						if node.Labels[key] != val {
							return false
						}
					}
					return true
				}), "%s: no node has %v", check.ID(), check.NodeLabels)
			}
		})
	}
}

// jobLevels returns the topology levels a rendered Kueue Job asks for on its pod template.
func jobLevels(obj *GenericObject) []string {
	annotations := map[string]string{}
	for key, val := range obj.Metadata.Annotations {
		if val != nil {
			annotations[key] = *val
		}
	}
	spec, _ := obj.Spec.(map[string]interface{})
	tpl, _ := spec["template"].(map[string]interface{})
	meta, _ := tpl["metadata"].(map[string]interface{})
	podAnnotations, _ := meta["annotations"].(map[string]interface{})
	for key, val := range podAnnotations {
		annotations[key] = fmt.Sprint(val)
	}
	var levels []string
	for _, key := range []string{
		"kueue.x-k8s.io/podset-preferred-topology", "kueue.x-k8s.io/podset-required-topology",
	} {
		if level, ok := annotations[key]; ok {
			levels = append(levels, level)
		}
	}
	return levels
}

func toStrings(list interface{}) []string {
	var out []string
	for _, item := range list.([]interface{}) {
		out = append(out, fmt.Sprint(item))
	}
	return out
}
