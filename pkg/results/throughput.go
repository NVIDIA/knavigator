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
)

// Throughput holds pods scheduled per second, one sample per one-second window.
type Throughput struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean"`
	P50   float64 `json:"p50"`
	P90   float64 `json:"p90"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
}

// schedulingThroughput computes SchedulingThroughput as kubernetes
// test/integration/scheduler_perf/util.go (throughputCollector) does, from one-second pod timestamps.
func schedulingThroughput(pods []Pod) Throughput {
	perSec := map[int64]int{}
	var first, last int64
	for _, p := range pods {
		if p.Scheduled.IsZero() {
			continue
		}
		t := p.Scheduled.Unix()
		if len(perSec) == 0 || t < first {
			first = t
		}
		if len(perSec) == 0 || t > last {
			last = t
		}
		perSec[t]++
	}
	var v []float64
	skipped := 0
	// The first window is only the baseline, and empty windows share the rate of the next busy one.
	for t := first + 1; t <= last; t++ {
		n := perSec[t]
		if n == 0 {
			skipped++
			continue
		}
		rate := float64(n) / float64(skipped+1)
		for i := 0; i <= skipped; i++ {
			v = append(v, rate)
		}
		skipped = 0
	}
	if len(v) == 0 {
		return Throughput{}
	}
	sort.Float64s(v)
	var sum float64
	for _, x := range v {
		sum += x
	}
	pct := func(p int) float64 { return v[int(math.Ceil(float64(len(v)*p)/100))-1] }
	return Throughput{Count: len(v), Mean: sum / float64(len(v)), P50: pct(50), P90: pct(90), P95: pct(95), P99: pct(99)}
}
