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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestShareByAccount(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	job := func(name, account string, weight float64, pods int) Job {
		return Job{Name: "default/" + name, Namespace: "default", Submitted: t0, Pods: pods, PodRegexp: name + "-.*",
			Account: account, Weight: weight}
	}
	jobs := []Job{job("r1", "research", 2, 1), job("r2", "research", 0, 1), job("b1", "batch", 0, 2),
		job("u1", "idle", 0, 1), job("x", "", 3, 1)}
	pod := func(name string, gpus float64, from, to int) Pod {
		p := Pod{Namespace: "default", Name: name, GPUs: gpus, Created: t0, Scheduled: at(from)}
		if to > 0 {
			p.Finished = at(to)
		}
		return p
	}
	evicted := pod("b1-1", 4, 0, 900)
	evicted.Phase = phaseDeleted
	pods := []Pod{
		pod("r1-0", 4, 0, 1800),
		pod("r2-0", 2, 0, 0), // still running at the end, so it counts until then
		pod("b1-0", 4, 1800, 3600),
		evicted, // the GPU time it held counts, as in gpu_hours
		{Namespace: "default", Name: "u1-0", GPUs: 8, Created: t0},
		pod("x-0", 8, 0, 3600),     // no account
		pod("stray-0", 8, 0, 3600), // no job
	}

	s := Summarize(pods, jobs, 64, at(3600), Options{})
	share := func(v float64) *float64 { return &v }
	require.Equal(t, []AccountShare{
		{Account: "batch", Weight: 1, Jobs: 1, GPUHours: 3, Share: share(3.0 / 7)},
		{Account: "idle", Weight: 1, Jobs: 1, GPUHours: 0, Share: share(0)},
		{Account: "research", Weight: 2, Jobs: 2, GPUHours: 4, Share: share(4.0 / 7)},
	}, s.ShareByAccount, "the largest weight of an account's jobs counts, and an unset one is 1")

	s.ScaleTime(10)
	require.Equal(t, 30.0, s.ShareByAccount[0].GPUHours)
	require.Equal(t, 3.0/7, *s.ShareByAccount[0].Share, "shares do not scale")

	data, err := json.Marshal(Summarize(pods[4:5], jobs[3:4], 64, at(3600), Options{}))
	require.NoError(t, err)
	require.Contains(t, string(data), `"share_by_account":[{"account":"idle","weight":1,"jobs":1,"gpu_hours":0,"share":null}]`,
		"no account's pod was placed")

	data, err = json.Marshal(Summarize(pods, jobs[4:], 64, at(3600), Options{}))
	require.NoError(t, err)
	require.NotContains(t, string(data), "share_by_account")
}
