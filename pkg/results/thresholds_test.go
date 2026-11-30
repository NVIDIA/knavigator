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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestThresholds(t *testing.T) {
	dirs := writeRuns(t,
		`{"gpu_utilization": 0.5, "job_wait_sec": {"count": 2, "mean": 3, "p95": 10, "max": 10},
		  "wait_by_footprint": [{"bucket": "17+", "jobs": 2}]}`,
		`{"gpu_utilization": 0.7, "job_wait_sec": {"count": 2, "mean": 3, "p95": 14, "max": 14},
		  "wait_by_footprint": [{"bucket": "17+", "jobs": 2}]}`,
	)
	spreads, err := Aggregate(dirs)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "thresholds.yaml")
	write := func(s string) {
		require.NoError(t, os.WriteFile(path, []byte(s), 0o644))
	}

	// The means are p95 12 and utilization 0.6.
	write(`
- {metric: job_wait_sec, stat: p95, limit: 13, expectLower: true}
- {metric: gpu_utilization, limit: 0.5}
- {metric: wait_by_footprint_jobs, labels: {bucket: "17+"}, limit: 3, expectLower: true}
`)
	ts, err := LoadThresholds(path)
	require.NoError(t, err)
	require.NoError(t, CheckThresholds(spreads, ts))

	// A mean equal to the limit fails, as in scheduler_perf.
	write(`
- {metric: job_wait_sec, stat: p95, limit: 11, expectLower: true}
- {metric: gpu_utilization, limit: 0.6}
- {metric: job_wait_sec, stat: p99, limit: 1}
- {metric: pods, limit: 1}
`)
	ts, err = LoadThresholds(path)
	require.NoError(t, err)
	require.EqualError(t, CheckThresholds(spreads, ts), `4 of 4 thresholds failed:
job_wait_sec{stat=p95}: mean 12 is not below the limit 11
gpu_utilization: mean 0.6 is not above the limit 0.6
job_wait_sec{stat=p99}: no run reported it
pods: no run reported it`)

	write(`- {metric: gpu_utilization, limit: 0.6, expect_lower: true}`)
	_, err = LoadThresholds(path)
	require.ErrorContains(t, err, `unknown field "expect_lower"`)
}
