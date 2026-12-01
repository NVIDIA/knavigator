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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSchedulingThroughput(t *testing.T) {
	t0 := time.Unix(1000, 0)
	at := func(counts map[int]int) []Pod {
		pods := []Pod{{Created: t0}} // never scheduled, so ignored
		for sec, n := range counts {
			for range n {
				pods = append(pods, Pod{Scheduled: t0.Add(time.Duration(sec) * time.Second)})
			}
		}
		return pods
	}
	for _, tc := range []struct {
		name   string
		counts map[int]int
		want   Throughput
	}{
		{"none", nil, Throughput{}},
		{"baseline only", map[int]int{0: 5}, Throughput{}},
		// Windows 1..4 give 10, 20, 30, 40; ranks ceil(4*p/100) are 2, 4, 4, 4.
		{"steady", map[int]int{0: 7, 1: 10, 2: 20, 3: 30, 4: 40},
			Throughput{Count: 4, Mean: 25, P50: 20, P90: 40, P95: 40, P99: 40}},
		// Windows 2 and 3 are empty, so window 4 spreads its 9 pods over three: 6, then 3, 3, 3.
		{"gap", map[int]int{0: 1, 1: 6, 4: 9},
			Throughput{Count: 4, Mean: 3.75, P50: 3, P90: 6, P95: 6, P99: 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, schedulingThroughput(at(tc.counts)))
		})
	}
}

func TestScaleTimeKeepsSchedulingThroughput(t *testing.T) {
	want := Throughput{Count: 4, Mean: 25, P50: 20, P90: 40, P95: 40, P99: 40}
	s := Summary{SchedulingThroughput: want}
	s.ScaleTime(60)
	require.Equal(t, want, s.SchedulingThroughput)
}
