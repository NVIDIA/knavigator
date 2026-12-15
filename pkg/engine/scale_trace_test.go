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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// The scale trace READMEs publish these digests, and runs are compared only when theirs match.
func TestScaleTraceDigests(t *testing.T) {
	for workflow, want := range map[string]string{
		"run-trace.yaml":      "dbe907b7a896",
		"run-mixed-1024.yaml": "6fa018df40b6",
	} {
		w, err := config.NewFromFile("../../resources/benchmarks/scale-trace/workflows/"+workflow, config.Vars{"BENCHMARK_TEMPLATE": "job.yaml"})
		require.NoError(t, err)
		var task *SubmitTraceTask
		for _, cfg := range w.Tasks {
			if cfg.Type == TaskSubmitTrace {
				task = &SubmitTraceTask{BaseTask: BaseTask{taskType: cfg.Type, taskID: cfg.ID}}
				require.NoError(t, task.validate(cfg.Params))
			}
		}
		require.NotNil(t, task, workflow)
		_, jobs := task.source()
		require.Equal(t, want, traceDigest(jobs), workflow)
	}
}
