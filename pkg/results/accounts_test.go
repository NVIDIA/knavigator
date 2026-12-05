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
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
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
	// Weights 2, 1, 1; batch and idle wait all run. Until 1800 batch and idle are owed a quarter
	// (batch has 4 of 10, then 0 of 6 after the eviction at 900); from 1800 research keeps its 2 of
	// 6 and they are owed a third each, batch holding 4 of 6.
	require.InDelta(t, (0.15*900-0.25*900+(4.0/6-1.0/3)*1800)/3600, *s.ShareByAccount[0].DeviationWhileWaiting, 1e-12)
	require.InDelta(t, (-0.25-1.0/3)/2, *s.ShareByAccount[1].DeviationWhileWaiting, 1e-12)
	require.Nil(t, s.ShareByAccount[2].DeviationWhileWaiting, "research never waited")
	for i := range s.ShareByAccount {
		s.ShareByAccount[i].DeviationWhileWaiting = nil
	}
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
	require.Contains(t, string(data), `"share_by_account":[{"account":"idle","weight":1,"jobs":1,"gpu_hours":0,"share":null,"deviation_while_waiting":null}]`,
		"no account's pod was placed")

	data, err = json.Marshal(Summarize(pods, jobs[4:], 64, at(3600), Options{}))
	require.NoError(t, err)
	require.NotContains(t, string(data), "share_by_account")
}

func TestAccountFairness(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	job := func(name, account string, weight float64, submitted, pods int) Job {
		return Job{Name: "default/" + name, Namespace: "default", Submitted: at(submitted), Pods: pods,
			PodRegexp: name + "-.*", Account: account, Weight: weight}
	}
	pod := func(name string, gpus float64, created, from, to int) Pod {
		p := Pod{Namespace: "default", Name: name, GPUs: gpus, Created: at(created), Scheduled: at(from)}
		if to > 0 {
			p.Finished = at(to)
		}
		return p
	}
	// research is owed 2/3 and batch 1/3. batch waits [10,60) with 2 of 8, then 10, then 8 GPUs in
	// use; research waits [20,30) with 6 of 8.
	jobs := []Job{job("r1", "research", 2, 0, 1), job("r2", "research", 2, 20, 1),
		job("b1", "batch", 1, 0, 1), job("b2", "batch", 1, 10, 1), job("b0", "batch", 1, 0, 0)}
	pods := []Pod{pod("r1-0", 6, 0, 0, 60), pod("r2-0", 2, 20, 30, 50), pod("b1-0", 2, 0, 0, 0), pod("b2-0", 4, 10, 60, 0)}

	s := Summarize(pods, jobs, 16, at(100), Options{})
	batch, research := s.ShareByAccount[0], s.ShareByAccount[1]
	require.InDelta(t, ((0.25-1.0/3)*30+(0.2-1.0/3)*20)/50, *batch.DeviationWhileWaiting, 1e-12)
	require.InDelta(t, 0.75-2.0/3, *research.DeviationWhileWaiting, 1e-12)
	require.InDelta(t, -*batch.DeviationWhileWaiting, *s.ShareShortfallMax, 1e-12)
	x := []float64{(0.25*30 + 0.2*20) / (50.0 / 3), 0.75 / (2.0 / 3)}
	require.InDelta(t, (x[0]+x[1])*(x[0]+x[1])/(2*(x[0]*x[0]+x[1]*x[1])), *s.ShareJain, 1e-12)

	// One account alone: a wait counts only while GPUs are in use, at its full target.
	solo := []Job{job("s1", "solo", 0, 0, 1), job("s2", "solo", 0, 50, 1)}
	s = Summarize([]Pod{pod("s1-0", 2, 0, 5, 0), {Namespace: "default", Name: "s2-0", GPUs: 2, Created: at(50)}}, solo, 16, at(100), Options{})
	require.Equal(t, 0.0, *s.ShareByAccount[0].DeviationWhileWaiting)
	require.Equal(t, 0.0, *s.ShareShortfallMax)
	require.Equal(t, 1.0, *s.ShareJain)

	// Only b waited, and it got none of the GPUs in use, so Jain's index has nothing to compare.
	s = Summarize([]Pod{pod("a1-0", 2, 0, 0, 0), {Namespace: "default", Name: "b1-0", GPUs: 2, Created: at(0)}},
		[]Job{job("a1", "a", 0, 0, 1), job("b1", "b", 0, 0, 1)}, 16, at(100), Options{})
	require.Equal(t, -0.5, *s.ShareByAccount[1].DeviationWhileWaiting)
	require.Equal(t, 0.5, *s.ShareShortfallMax)
	require.Nil(t, s.ShareJain)

	// Max-min, equal weights, 16 GPUs: a holds 2 and wants no more, so it keeps its 1/8, and b, c
	// and d, which wait holding 9, 4 and 1, are owed 7/24 each. d is the furthest below.
	var mm []Job
	var mmPods []Pod
	for _, h := range []struct {
		account string
		gpus    float64
		waits   bool
	}{{"a", 2, false}, {"b", 9, true}, {"c", 4, true}, {"d", 1, true}} {
		mm = append(mm, job(h.account+"1", h.account, 0, 0, 1))
		mmPods = append(mmPods, pod(h.account+"1-0", h.gpus, 0, 0, 0))
		if h.waits {
			mm = append(mm, job(h.account+"2", h.account, 0, 0, 1))
		}
	}
	s = Summarize(mmPods, mm, 16, at(100), Options{})
	level := (1 - 2.0/16) / 3
	require.Nil(t, s.ShareByAccount[0].DeviationWhileWaiting)
	for i, held := range []float64{9, 4, 1} {
		require.InDelta(t, held/16-level, *s.ShareByAccount[i+1].DeviationWhileWaiting, 1e-12)
	}
	require.InDelta(t, level-1.0/16, *s.ShareShortfallMax, 1e-12, "the largest shortfall, not the largest deviation")
	x = []float64{9.0 / 16 / level, 4.0 / 16 / level, 1.0 / 16 / level}
	require.InDelta(t, (x[0]+x[1]+x[2])*(x[0]+x[1]+x[2])/(3*(x[0]*x[0]+x[1]*x[1]+x[2]*x[2])), *s.ShareJain, 1e-12)

	// b's pod is evicted at 20 and never replaced, so b waits with none of the 8 GPUs, as a did.
	evicted := pod("b1-0", 8, 0, 0, 20)
	evicted.Phase = phaseDeleted
	s = Summarize([]Pod{evicted, {Namespace: "default", Name: "b1-1", GPUs: 8, Created: at(20)}, pod("a1-0", 8, 10, 20, 0)},
		[]Job{job("a1", "a", 0, 10, 1), job("b1", "b", 0, 0, 1)}, 8, at(100), Options{})
	require.Equal(t, -0.5, *s.ShareByAccount[0].DeviationWhileWaiting)
	require.Equal(t, -0.5, *s.ShareByAccount[1].DeviationWhileWaiting)

	// The largest weight against the smallest leaves no rounding behind once its account is fixed.
	s = Summarize([]Pod{pod("big1-0", 4, 0, 0, 0), pod("small1-0", 4, 0, 0, 0)},
		[]Job{job("big1", "big", 1e6, 0, 1), job("small1", "small", 1e-6, 0, 1), job("small2", "small", 1e-6, 0, 1)}, 8, at(100), Options{})
	require.Equal(t, 0.0, *s.ShareByAccount[1].DeviationWhileWaiting, "small holds all that big leaves")
	_, err := json.Marshal(s)
	require.NoError(t, err)

	// a's zero-pod job never waits but its 6 GPUs count, so b, waiting with 2 of 8, is a quarter short.
	s = Summarize([]Pod{pod("a0-0", 6, 0, 0, 0), pod("b1-0", 2, 0, 0, 0)},
		[]Job{job("a0", "a", 0, 0, 0), job("b1", "b", 0, 0, 1), job("b2", "b", 0, 0, 1)}, 8, at(100), Options{})
	require.Nil(t, s.ShareByAccount[0].DeviationWhileWaiting)
	require.Equal(t, -0.25, *s.ShareByAccount[1].DeviationWhileWaiting)

	// Accounts that hold exactly what their weights give them read exactly 0 and Jain's index 1.
	s = Summarize([]Pod{pod("p1-0", 3, 0, 0, 0), pod("q1-0", 7, 0, 0, 0)},
		[]Job{job("p1", "p", 3, 0, 1), job("p2", "p", 3, 0, 1), job("q1", "q", 7, 0, 1), job("q2", "q", 7, 0, 1)}, 10, at(100), Options{})
	require.Equal(t, 0.0, *s.ShareByAccount[0].DeviationWhileWaiting)
	require.Equal(t, 0.0, *s.ShareShortfallMax)
	require.Equal(t, 1.0, *s.ShareJain)

	// The same with decimal weights, whose sum is not exact in binary.
	s = Summarize([]Pod{pod("d1-0", 3, 0, 0, 0), pod("e1-0", 6, 0, 0, 0), pod("f1-0", 1, 0, 0, 0)},
		[]Job{job("d1", "d", 0.3, 0, 1), job("d2", "d", 0.3, 0, 1), job("e1", "e", 0.6, 0, 1), job("e2", "e", 0.6, 0, 1),
			job("f1", "f", 0.1, 0, 1), job("f2", "f", 0.1, 0, 1)}, 10, at(100), Options{})
	require.Equal(t, 0.0, *s.ShareShortfallMax)
	require.Equal(t, 1.0, *s.ShareJain)

	// z holds 20 of 100 and keeps it; p and q wait with 24 and 56, exactly weights 3 and 7.
	s = Summarize([]Pod{pod("z1-0", 20, 0, 0, 0), pod("p1-0", 24, 0, 0, 0), pod("q1-0", 56, 0, 0, 0)},
		[]Job{job("z1", "z", 100, 0, 1), job("p1", "p", 3, 0, 1), job("p2", "p", 3, 0, 1), job("q1", "q", 7, 0, 1), job("q2", "q", 7, 0, 1)},
		100, at(100), Options{})
	require.Equal(t, 0.0, *s.ShareByAccount[0].DeviationWhileWaiting)
	require.Equal(t, 0.0, *s.ShareShortfallMax)
	require.Equal(t, 1.0, *s.ShareJain)

	// Within 1e-9 GPUs counts as exact: big is owed 8e-10 GPUs under its 8 (1e-4), then 1.6e-9 (2e-4).
	for _, c := range []struct{ small, big float64 }{{1e-4, 0}, {2e-4, 1 - 1e6/(1e6+2e-4)}} {
		s = Summarize([]Pod{pod("big1-0", 8, 0, 0, 0)},
			[]Job{job("big1", "big", 1e6, 0, 1), job("big2", "big", 1e6, 0, 1), job("small1", "small", c.small, 0, 1)}, 8, at(100), Options{})
		require.InDelta(t, c.big, *s.ShareByAccount[0].DeviationWhileWaiting, 1e-15)
		require.Less(t, *s.ShareByAccount[1].DeviationWhileWaiting, 0.0)
		require.Equal(t, 0.5, *s.ShareJain, "small waited with none of the GPUs")
	}

	// A wait counts while GPUs sit idle: b's jobs each wait 1 s on 64 GPUs where a holds 8.
	var idleJobs []Job
	idlePods := []Pod{pod("a1-0", 8, 0, 0, 0)}
	idleJobs = append(idleJobs, job("a1", "a", 0, 0, 1))
	for k := 0; k < 9; k++ {
		name := fmt.Sprintf("b%d", k)
		idleJobs = append(idleJobs, job(name, "b", 0, k*11, 1))
		idlePods = append(idlePods, pod(name+"-0", 1, k*11, k*11+1, k*11+2))
	}
	s = Summarize(idlePods, idleJobs, 64, at(100), Options{})
	require.Equal(t, -0.5, *s.ShareByAccount[1].DeviationWhileWaiting)

	// A failed pod gives up its place: b waits until its retry is placed, after the retry's eviction,
	// and to the end if never retried. A replacement placed before the eviction ends counts at once.
	failed, retry := pod("b1-0", 8, 0, 0, 10), pod("b1-1", 8, 10, 10, 20)
	failed.Phase, retry.Phase = string(corev1.PodFailed), phaseDeleted
	minusHalf := -0.5
	for _, tc := range []struct {
		pods []Pod
		want *float64
	}{
		{[]Pod{retry, failed, {Namespace: "default", Name: "b1-2", GPUs: 8, Created: at(20)}}, &minusHalf},
		{[]Pod{failed, pod("b1-1", 8, 10, 50, 0)}, &minusHalf},
		{[]Pod{failed}, &minusHalf},
		{[]Pod{evicted, pod("b1-1", 8, 15, 15, 0)}, nil},
	} {
		s = Summarize(append(tc.pods, pod("a1-0", 8, 20, 20, 0)),
			[]Job{job("a1", "a", 0, 20, 1), job("b1", "b", 0, 0, 1)}, 8, at(100), Options{})
		require.Equal(t, tc.want, s.ShareByAccount[1].DeviationWhileWaiting, tc.pods)
	}

	// In a 2-pod job, b waits until both pods run: from 0 to 15, and from the failure to the retry at 30.
	s = Summarize([]Pod{failed, pod("b1-1", 8, 0, 15, 0), pod("b1-2", 8, 10, 30, 0), pod("a1-0", 24, 15, 15, 0)},
		[]Job{job("a1", "a", 0, 15, 1), job("b1", "b", 0, 0, 2)}, 8, at(100), Options{})
	require.InDelta(t, -0.25*15/25, *s.ShareByAccount[1].DeviationWhileWaiting, 1e-12)
	succeeded, evictedRetry := pod("b1-1", 8, 0, 0, 20), pod("b1-2", 8, 30, 30, 40)
	evictedRetry.Phase = phaseDeleted
	s = Summarize([]Pod{failed, succeeded, evictedRetry, pod("a1-0", 8, 0, 0, 0)},
		[]Job{job("a1", "a", 0, 0, 1), job("b1", "b", 0, 0, 2)}, 8, at(100), Options{})
	require.Equal(t, -35.0/80, *s.ShareByAccount[1].DeviationWhileWaiting, "a pod that succeeded keeps its place")
	early := Pod{Namespace: "default", Name: "b1-0", GPUs: 8, Created: at(0), Finished: at(5), Phase: string(corev1.PodFailed)}
	s = Summarize([]Pod{early, pod("b1-1", 8, 5, 10, 0), pod("a1-0", 8, 0, 0, 0)},
		[]Job{job("a1", "a", 0, 0, 1), job("b1", "b", 0, 0, 1)}, 8, at(100), Options{})
	require.Equal(t, -0.5, *s.ShareByAccount[1].DeviationWhileWaiting, "a pod that failed unplaced held no place")

	// b1's pod stamped at 10 counts from b1's submission at 10.5, when b holds 4 of 12, owed half.
	gang := job("b1", "b", 0, 0, 2)
	gang.Submitted = at(10).Add(500 * time.Millisecond)
	s = Summarize([]Pod{pod("a1-0", 8, 0, 0, 11), pod("b1-0", 4, 10, 10, 0), pod("b1-1", 4, 10, 30, 0)},
		[]Job{job("a1", "a", 0, 0, 1), gang}, 8, at(100), Options{})
	require.InDelta(t, (4.0/12-0.5)*0.5/19.5, *s.ShareByAccount[1].DeviationWhileWaiting, 1e-12)

	// c's job comes after the end at 40, so it neither waits nor stretches the last interval.
	s = Summarize([]Pod{pod("a1-0", 4, 0, 0, 0), pod("b1-0", 4, 0, 0, 20)},
		[]Job{job("a1", "a", 0, 0, 1), job("a2", "a", 0, 0, 1), job("b1", "b", 0, 0, 1), job("b2", "b", 0, 0, 1), job("c1", "c", 0, 100, 1)},
		8, at(40), Options{})
	require.InDelta(t, 0.25, *s.ShareByAccount[0].DeviationWhileWaiting, 1e-12)
	require.InDelta(t, -0.25, *s.ShareByAccount[1].DeviationWhileWaiting, 1e-12)
	require.Nil(t, s.ShareByAccount[2].DeviationWhileWaiting)

	s = Summarize([]Pod{pod("s1-0", 2, 0, 5, 0)}, solo[:1], 16, at(100), Options{})
	require.Nil(t, s.ShareByAccount[0].DeviationWhileWaiting, "s1 waited only while nothing was in use")
	data, err := json.Marshal(s)
	require.NoError(t, err)
	require.Contains(t, string(data), `"deviation_while_waiting":null`)
	require.Contains(t, string(data), `"share_shortfall_max":null,"share_jain":null`)
}

// The sweep matches a max-min count taken every half second, where all changes fall, on random runs.
func TestAccountFairnessRandom(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	r := rand.New(rand.NewPCG(5, 0)) // #nosec G404 -- seeded so the random runs are reproducible; not a security use
	const end = 200
	weight := map[string]float64{"a": 1, "b": 2, "c": 0.5}
	checked := 0
	for run := 0; run < 300; run++ {
		accounts := []string{"a", "b", "c"}[:1+r.IntN(3)]
		var jobs []Job
		var pods []Pod
		for k := 0; k < 1+r.IntN(12); k++ {
			name, account := fmt.Sprintf("j%d", k), accounts[r.IntN(len(accounts))]
			sub, size := r.IntN(end), 1+r.IntN(2)
			jobs = append(jobs, Job{Name: "default/" + name, Namespace: "default", Submitted: at(sub), Pods: size,
				PodRegexp: name + "-.*", Account: account, Weight: weight[account]})
			for slot := 0; slot < size; slot++ {
				created := sub
				for attempt := 0; attempt < 3 && created < end; attempt++ {
					p := Pod{Namespace: "default", Name: fmt.Sprintf("%s-%d-%d", name, slot, attempt), GPUs: float64(1 + r.IntN(8)), Created: at(created)}
					pods = append(pods, p)
					if r.IntN(4) == 0 {
						break
					}
					from := created + r.IntN(end-created)
					pods[len(pods)-1].Scheduled = at(from)
					if r.IntN(3) == 0 {
						break
					}
					to := from + 1 + r.IntN(end-from)
					pods[len(pods)-1].Finished = at(to)
					phase := []string{"", string(corev1.PodFailed), phaseDeleted, phaseDeleted}[r.IntN(4)]
					if phase == string(corev1.PodFailed) && r.IntN(2) == 0 {
						pods[len(pods)-1].Finished = at(to).Add(time.Second / 2)
					}
					pods[len(pods)-1].Phase = phase
					if phase == "" || phase == string(corev1.PodFailed) && r.IntN(2) == 0 {
						break
					}
					created = to + r.IntN(20)
					if phase == phaseDeleted {
						created = max(from, to-r.IntN(3))
					}
				}
			}
		}

		waited, deviation := map[string]float64{}, map[string]float64{}
		for half := 0; half < 2*end; half++ {
			now := t0.Add(time.Duration(half) * time.Second / 2)
			used, waiting := map[string]float64{}, map[string]bool{}
			var inUse float64
			for _, j := range jobs {
				placed := 0
				for _, p := range pods {
					if p.Name[:len(j.PodRegexp)-2] != j.PodRegexp[:len(j.PodRegexp)-2] || p.Scheduled.IsZero() || p.Scheduled.After(now) {
						continue
					}
					ended := !p.Finished.IsZero() && !p.Finished.After(now)
					if !ended {
						used[j.Account] += p.GPUs
						inUse += p.GPUs
					}
					if !ended || p.Phase == "" {
						placed++
					}
				}
				if !j.Submitted.After(now) && placed < j.Pods {
					waiting[j.Account] = true
				}
			}
			if inUse == 0 || len(waiting) == 0 {
				continue
			}
			fixed := map[string]bool{}
			level := 0.0
			for changed := true; changed; {
				changed = false
				free, weights := 1.0, 0.0
				for _, a := range accounts {
					switch {
					case fixed[a]:
						free -= used[a] / inUse
					case waiting[a] || used[a] > 0:
						weights += weight[a]
					}
				}
				level = free / weights
				for _, a := range accounts {
					if !fixed[a] && !waiting[a] && used[a] > 0 && used[a]/inUse <= level*weight[a] {
						fixed[a], changed = true, true
					}
				}
			}
			for a := range waiting {
				waited[a]++
				deviation[a] += used[a]/inUse - level*weight[a]
			}
		}

		s := Summarize(pods, jobs, 64, at(end), Options{})
		for _, row := range s.ShareByAccount {
			if waited[row.Account] == 0 {
				require.Nil(t, row.DeviationWhileWaiting, "run %d account %s", run, row.Account)
				continue
			}
			checked++
			require.InDelta(t, deviation[row.Account]/waited[row.Account], *row.DeviationWhileWaiting, 1e-9, "run %d account %s", run, row.Account)
		}
	}
	require.Greater(t, checked, 300, "most runs have an account that waits")
}
