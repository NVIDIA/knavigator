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
	"sort"
	"time"
)

// AccountShare is one account's use of the GPUs over the run.
type AccountShare struct {
	Account string `json:"account"`
	// Weight is the share the account is owed relative to the others, 1 unless set.
	Weight   float64 `json:"weight"`
	Jobs     int     `json:"jobs"`
	GPUHours float64 `json:"gpu_hours"`
	// Share is the account's GPU-hours over those of every account; null when no account's pods
	// used any GPU time.
	Share *float64 `json:"share"`
}

// byAccount adds up the GPU time of each account's pods, which assignJobs has matched to jobs.
// Pods still running at end count until end, as in gpu_hours.
func byAccount(pods []Pod, jobs []Job, end time.Time) []AccountShare {
	rows := map[string]*AccountShare{}
	accountOf := map[string]string{}
	for _, j := range jobs {
		if j.Account == "" {
			continue
		}
		r := rows[j.Account]
		if r == nil {
			r = &AccountShare{Account: j.Account}
			rows[j.Account] = r
		}
		r.Jobs++
		// Jobs of one account can carry different weights, as from two SubmitTrace tasks; the
		// largest counts.
		w := j.Weight
		if w <= 0 {
			w = 1
		}
		r.Weight = max(r.Weight, w)
		accountOf[j.Name] = j.Account
	}

	podsOf := map[string][]Pod{}
	for _, p := range pods {
		if a, ok := accountOf[p.Job]; ok {
			podsOf[a] = append(podsOf[a], p)
		}
	}
	out := make([]AccountShare, 0, len(rows))
	for a, r := range rows {
		r.GPUHours = heldGPUHours(podsOf[a], end)
		out = append(out, *r)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Account < out[b].Account })

	var total float64
	for _, r := range out {
		total += r.GPUHours
	}
	if total > 0 {
		for i := range out {
			share := out[i].GPUHours / total
			out[i].Share = &share
		}
	}
	return out
}
