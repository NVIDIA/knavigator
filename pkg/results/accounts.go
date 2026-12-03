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
	"math"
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
	// DeviationWhileWaiting is the time-weighted mean of the account's share of the GPUs that
	// accounts have in use minus its target, over the time it had a job waiting while they had GPUs
	// in use; null when it never did.
	DeviationWhileWaiting *float64 `json:"deviation_while_waiting"`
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

// accountEvent is one change to a job: its submission, or a pod of it placed or ended.
type accountEvent struct {
	at     time.Time
	job    int
	submit bool
	// placed and gpus are the change in the job's placed pods, not counting evicted ones, and in
	// their GPUs in use.
	placed int
	gpus   float64
}

// cappedAccount is an account with GPUs in use and no job waiting, which is owed at most what it
// holds.
type cappedAccount struct {
	used, weight float64
	fixed        bool
}

// accountJob tracks whether a job with an account is waiting.
type accountJob struct {
	account, pods, placed int
	submitted             bool
}

// waiting reports whether the job asks for pods it does not have: from submission until all its
// pods are placed, and again from an eviction until a replacement is placed. A pod that failed
// still counts as placed, as in the drain check.
func (j accountJob) waiting() bool { return j.submitted && j.placed < j.pods }

// accountFairness compares each account's share of the GPUs that accounts have in use with its
// target, over the time it had a job waiting while they had GPUs in use, and sets the rows'
// DeviationWhileWaiting. Targets are a weighted max-min split of those GPUs: an account with no
// job waiting is owed at most what it holds, and the rest goes to the other accounts in use or
// waiting by weight. It returns share_shortfall_max and share_jain, nil when no account waited
// while they had GPUs in use; share_jain is also nil when none that waited got any GPUs while it
// waited.
func accountFairness(rows []AccountShare, pods []Pod, jobs []Job, end time.Time) (shortfall, jain *float64) {
	index := make(map[string]int, len(rows))
	for i, r := range rows {
		index[r.Account] = i
	}
	var states []accountJob
	var events []accountEvent
	jobOf := map[string]int{}
	for _, j := range jobs {
		a, ok := index[j.Account]
		if !ok {
			continue
		}
		jobOf[j.Name] = len(states)
		events = append(events, accountEvent{at: j.Submitted, job: len(states), submit: true})
		states = append(states, accountJob{account: a, pods: j.Pods})
	}
	for _, p := range pods {
		k, ok := jobOf[p.Job]
		if !ok || p.Scheduled.IsZero() {
			continue
		}
		events = append(events, accountEvent{at: p.Scheduled, job: k, placed: 1, gpus: p.GPUs})
		if !p.Finished.IsZero() {
			e := accountEvent{at: p.Finished, job: k, gpus: -p.GPUs}
			if p.Phase == phaseDeleted {
				e.placed = -1
			}
			events = append(events, e)
		}
	}
	sort.Slice(events, func(a, b int) bool { return events[a].at.Before(events[b].at) })

	used := make([]float64, len(rows))
	waiting := make([]int, len(rows))
	// Seconds each account waited, and the integrals over that time of its share and its target.
	waited, got, owed := make([]float64, len(rows)), make([]float64, len(rows)), make([]float64, len(rows))
	var capped []cappedAccount
	// Events at or after end, as from a job submitted after the results were taken, are left out.
	for i := 0; i < len(events) && events[i].at.Before(end); {
		t := events[i].at
		for ; i < len(events) && events[i].at.Equal(t); i++ {
			e := events[i]
			s := &states[e.job]
			before := s.waiting()
			s.submitted = s.submitted || e.submit
			s.placed += e.placed
			used[s.account] += e.gpus
			if after := s.waiting(); after != before {
				if after {
					waiting[s.account]++
				} else {
					waiting[s.account]--
				}
			}
		}
		next := end
		if i < len(events) && events[i].at.Before(end) {
			next = events[i].at
		}
		var inUse, waitingWeight float64
		capped = capped[:0]
		for a := range rows {
			inUse += used[a]
			switch {
			case waiting[a] > 0:
				waitingWeight += rows[a].Weight
			case used[a] > 0:
				capped = append(capped, cappedAccount{used: used[a], weight: rows[a].Weight})
			}
		}
		// With no GPU in use there is no split to compare; the wait shows in job_wait_sec.
		if inUse == 0 || waitingWeight == 0 {
			continue
		}
		dt := next.Sub(t).Seconds()
		// The level is the GPUs an account gets per unit of weight. An account that holds no more than
		// the level gives it keeps what it holds, which only raises the level for the rest, so
		// repeat until no account changes. The sums start over each pass, so a large weight taken
		// back out leaves no rounding behind, and GPU counts are whole numbers, so free is exact.
		var free, weights float64
		for changed := true; changed; {
			changed = false
			free, weights = inUse, waitingWeight
			for _, c := range capped {
				if c.fixed {
					free -= c.used
				} else {
					weights += c.weight
				}
			}
			for k := range capped {
				if c := &capped[k]; !c.fixed && c.used <= free/weights*c.weight {
					c.fixed, changed = true, true
				}
			}
		}
		for a := range rows {
			if waiting[a] == 0 {
				continue
			}
			// Sums of decimal weights can miss by a rounding error, so an account owed within 1e-9 GPUs
			// of the GPUs it holds is owed exactly those.
			owedGPUs := free * rows[a].Weight / weights
			if used[a] > 0 && math.Abs(owedGPUs-used[a]) < 1e-9 {
				owedGPUs = used[a]
			}
			share, target := used[a]/inUse, owedGPUs/inUse
			waited[a] += dt
			got[a] += share * dt
			owed[a] += target * dt
		}
	}

	var n, sum, squares, worst float64
	for a := range rows {
		if waited[a] == 0 {
			continue
		}
		d := (got[a] - owed[a]) / waited[a]
		rows[a].DeviationWhileWaiting = &d
		worst = math.Max(worst, -d)
		x := got[a] / owed[a]
		n, sum, squares = n+1, sum+x, squares+x*x
	}
	if n == 0 {
		return nil, nil
	}
	shortfall = &worst
	if squares > 0 {
		j := sum * sum / (n * squares)
		jain = &j
	}
	return shortfall, jain
}
