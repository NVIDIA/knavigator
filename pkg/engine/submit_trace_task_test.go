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
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
)

// Changing any one field of one job changes the digest, and the sample trace's digest is pinned,
// so a format change that would split old runs from new fails here.
func TestTraceDigest(t *testing.T) {
	jobs, err := readTrace("../../resources/traces/trace.csv")
	require.NoError(t, err)
	base := traceDigest(jobs)
	require.Equal(t, "b5a2887c4f7c", base)

	for name, change := range map[string]func(*traceJob){
		"id":       func(j *traceJob) { j.ID++ },
		"class":    func(j *traceJob) { j.Class += "x" },
		"account":  func(j *traceJob) { j.Account += "x" },
		"submit":   func(j *traceJob) { j.Submit += 0.001 },
		"runtime":  func(j *traceJob) { j.Runtime += 0.001 },
		"gpus":     func(j *traceJob) { j.GPUs++ },
		"gangSize": func(j *traceJob) { j.GangSize++ },
		"priority": func(j *traceJob) { j.Priority++ },
	} {
		changed := slices.Clone(jobs)
		change(&changed[1])
		require.NotEqual(t, base, traceDigest(changed), name)
	}

	// Under half a millisecond on a whole-millisecond time keeps the digest.
	changed := slices.Clone(jobs)
	changed[1].Submit += 0.0004
	changed[1].Runtime += 0.0004
	require.Equal(t, base, traceDigest(changed))
}

func TestGenerateTrace(t *testing.T) {
	inference := traceClass{Name: "inference", Jobs: 300, ArrivalInterval: 6, GPUs: []int{1},
		Priorities: []int{100, 500}, Accounts: []weightedValue{{Name: "inference", Weight: 1}}}
	inference.Runtime.Mu, inference.Runtime.Sigma, inference.Runtime.Max = 5, 0.9, 1200
	training := traceClass{Name: "training", Jobs: 100, ArrivalInterval: 40, GPUs: []int{2, 4},
		GangFraction: 0.5, GangSizes: []int{2, 16}, GangGPUs: 8,
		Accounts: []weightedValue{{Name: "research", Weight: 0.6}, {Name: "trading", Weight: 0.4}}}
	training.Runtime.Mu, training.Runtime.Sigma, training.Runtime.Max = 8.4, 1.1, 14400
	classes := []traceClass{inference, training}

	jobs := generateTrace(classes, 7)
	require.Equal(t, jobs, generateTrace(classes, 7))
	require.NotEqual(t, jobs, generateTrace(classes, 8))
	require.Len(t, jobs, 400)
	require.Equal(t, traceDigest(jobs), traceDigest(generateTrace(classes, 7)))
	require.NotEqual(t, traceDigest(jobs), traceDigest(generateTrace(classes, 8)))

	gangs, accounts := 0, map[string]int{}
	for i, j := range jobs {
		require.Equal(t, i+1, j.ID)
		if i > 0 {
			require.GreaterOrEqual(t, j.Submit, jobs[i-1].Submit)
		}
		require.Positive(t, j.Runtime)
		if j.Class == "inference" {
			require.Equal(t, 1, j.GPUs)
			require.Equal(t, 1, j.GangSize)
			require.LessOrEqual(t, j.Runtime, 1200.0)
		}
		if j.GangSize > 1 {
			gangs++
			require.Equal(t, 8, j.GPUs)
		}
		accounts[j.Account]++
	}
	require.InDelta(t, 50, gangs, 20)
	require.Equal(t, 300, accounts["inference"])
	require.InDelta(t, 60, accounts["research"], 20)
}

func TestGenerateTraceBursts(t *testing.T) {
	class := func(name string, jobs int, interval, start float64, regular bool) traceClass {
		c := traceClass{Name: name, Jobs: jobs, ArrivalInterval: interval, Start: start, Regular: regular, GPUs: []int{8}}
		c.Runtime.Mu, c.Runtime.Max = 8, 3600
		return c
	}
	trickle := class("trickle", 50, 60, 0, false)
	poisson := generateTrace([]traceClass{trickle}, 3)

	jobs := generateTrace([]traceClass{
		trickle,
		class("pile", 4, 0, 3600, false),
		class("spaced", 3, 7200, 1800, true),
	}, 3)

	submits := map[string][]float64{}
	for _, j := range jobs {
		submits[j.Class] = append(submits[j.Class], j.Submit)
	}
	require.Equal(t, []float64{3600, 3600, 3600, 3600}, submits["pile"], "interval 0 lands every job at start")
	require.Equal(t, []float64{1800, 9000, 16200}, submits["spaced"], "regular arrivals start at start, evenly spaced")
	for i, j := range poisson {
		require.Equal(t, j.Submit, submits["trickle"][i], "new classes leave an existing class's draws alone")
	}
}

func TestNewSubmitTraceTask(t *testing.T) {
	_, err := newSubmitTraceTask(nil, nil, &config.Task{Type: TaskSubmitTrace, ID: "trace"})
	require.Error(t, err)

	task := &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	require.EqualError(t, task.validate(map[string]interface{}{"refTaskId": "job"}),
		"SubmitTrace/trace: must specify classes or file")
	require.EqualError(t, task.validate(map[string]interface{}{
		"refTaskId": "job",
		"classes":   []interface{}{map[string]interface{}{"name": "a", "jobs": 1, "arrivalInterval": 1, "gpus": []int{1}}},
	}), `SubmitTrace/trace: class "a" needs jobs (-1 runs until stopped), positive runtime.max, and gpus`)
	require.EqualError(t, task.validate(map[string]interface{}{
		"refTaskId": "job",
		"classes": []interface{}{map[string]interface{}{"name": "a", "jobs": 1, "start": -1,
			"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60}}},
	}), `SubmitTrace/trace: class "a" has a negative arrivalInterval or start`)
	for _, size := range []int{0, -2} {
		require.EqualError(t, task.validate(map[string]interface{}{
			"refTaskId": "job",
			"classes": []interface{}{map[string]interface{}{"name": "a", "jobs": 1, "arrivalInterval": 1,
				"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60},
				"gangFraction": 1, "gangSizes": []int{2, size}}},
		}), fmt.Sprintf(`SubmitTrace/trace: class "a" has gangSize %d; sizes must be positive`, size))
	}
	for _, gpus := range []int{0, -2} {
		require.EqualError(t, task.validate(map[string]interface{}{
			"refTaskId": "job",
			"classes": []interface{}{map[string]interface{}{"name": "a", "jobs": 1, "arrivalInterval": 1,
				"gpus": []int{1, gpus}, "runtime": map[string]interface{}{"max": 60}}},
		}), fmt.Sprintf(`SubmitTrace/trace: class "a" has gpus %d; counts must be positive`, gpus))
	}
	require.NoError(t, task.validate(map[string]interface{}{
		"refTaskId": "job",
		"classes": []interface{}{map[string]interface{}{"name": "a", "jobs": 1, "arrivalInterval": 1,
			"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60}}},
	}))
	require.Equal(t, 1.0, task.Speedup)
}

func TestSubmitTraceValidateErrors(t *testing.T) {
	class := func(extra map[string]interface{}) []interface{} {
		c := map[string]interface{}{"name": "a", "jobs": 1, "arrivalInterval": 1,
			"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60}}
		for k, v := range extra {
			c[k] = v
		}
		return []interface{}{c}
	}

	testCases := []struct {
		name   string
		params map[string]interface{}
		err    string
	}{
		{
			name:   "missing refTaskId",
			params: map[string]interface{}{"classes": class(nil)},
			err:    "SubmitTrace/trace: must specify refTaskId",
		},
		{
			name:   "negative speedup",
			params: map[string]interface{}{"refTaskId": "job", "speedup": -1, "classes": class(nil)},
			err:    "SubmitTrace/trace: 'speedup' and 'timeLimitFactor' must be positive",
		},
		{
			name:   "negative timeLimitFactor",
			params: map[string]interface{}{"refTaskId": "job", "timeLimitFactor": -1, "classes": class(nil)},
			err:    "SubmitTrace/trace: 'speedup' and 'timeLimitFactor' must be positive",
		},
		{
			name:   "classes and file together",
			params: map[string]interface{}{"refTaskId": "job", "file": "trace.csv", "classes": class(nil)},
			err:    "SubmitTrace/trace: specify either classes or file, not both",
		},
		{
			name:   "gangFraction without gangSizes",
			params: map[string]interface{}{"refTaskId": "job", "classes": class(map[string]interface{}{"gangFraction": 0.5})},
			err:    `SubmitTrace/trace: class "a" has gangFraction but no gangSizes`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			task := &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
			require.EqualError(t, task.validate(tc.params), tc.err)
		})
	}

	task := &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	require.NoError(t, task.validate(map[string]interface{}{"refTaskId": "job", "classes": class(nil)}))
	require.Equal(t, 1.0, task.Speedup)
	require.Equal(t, 1.0, task.TimeLimitFactor)
}

func slowTraceTask(submit func(ctx context.Context, id int, params map[string]interface{}) error) *SubmitTraceTask {
	class := traceClass{Name: "a", Jobs: 3, ArrivalInterval: 0.004, GPUs: []int{1}}
	class.Runtime.Mu, class.Runtime.Max = 1, 10
	return &SubmitTraceTask{
		BaseTask:              BaseTask{taskType: TaskSubmitTrace, taskID: "trace"},
		submitTraceTaskParams: submitTraceTaskParams{Seed: 1, Speedup: 1, TimeLimitFactor: 1, Classes: []traceClass{class}},
		submitJob:             submit,
	}
}

func TestSubmitTraceIgnoresAPILatency(t *testing.T) {
	var submitted, inFlight, peak atomic.Int32
	task := slowTraceTask(func(_ context.Context, _ int, _ map[string]interface{}) error {
		n := inFlight.Add(1)
		for p := peak.Load(); n > p; p = peak.Load() {
			if peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		inFlight.Add(-1)
		submitted.Add(1)
		return nil
	})

	start := time.Now()
	require.NoError(t, task.Exec(context.Background()))

	// Three 100ms submissions planned within a few milliseconds overlap instead of queueing.
	require.Equal(t, int32(3), submitted.Load())
	require.Greater(t, peak.Load(), int32(1))
	require.Less(t, time.Since(start), 250*time.Millisecond)
}

func TestSubmitTraceReportsSubmitError(t *testing.T) {
	boom := errors.New("boom")
	task := slowTraceTask(func(ctx context.Context, id int, _ map[string]interface{}) error {
		if id == 1 {
			return boom
		}
		<-ctx.Done()
		return ctx.Err()
	})

	require.ErrorIs(t, task.Exec(context.Background()), boom)
}

func writeTrace(t *testing.T, content string) string {
	path := filepath.Join(t.TempDir(), "trace.csv")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

const traceHeader = "job_id,account,submit_time,duration,gpus,gang_size,priority\n"

func TestReadTrace(t *testing.T) {
	// The lab writes times with three decimals. Jobs 7 and 3 arrive first, together, and keep file order.
	path := writeTrace(t, "\ufeff"+traceHeader+
		"5,research,3630.500,600.000,8,4,0\n"+
		"7,trading,3600.000,90.250,1,1,500\n"+
		"3,infra,3600.000,45.000,2,1,-10\n")
	jobs, err := readTrace(path)
	require.NoError(t, err)
	require.Equal(t, []traceJob{
		{ID: 7, Account: "trading", Submit: 0, Runtime: 90.25, GPUs: 1, GangSize: 1, Priority: 500},
		{ID: 3, Account: "infra", Submit: 0, Runtime: 45, GPUs: 2, GangSize: 1, Priority: -10},
		{ID: 5, Account: "research", Submit: 30.5, Runtime: 600, GPUs: 8, GangSize: 4, Priority: 0},
	}, jobs)
}

func TestReadTraceErrors(t *testing.T) {
	testCases := []struct {
		name    string
		content string
		err     string
	}{
		{
			name:    "Case 1: wrong header",
			content: "id,account,submit,duration,gpus,gang_size,priority\n1,a,0,1,1,1,0\n",
			err:     "header must be job_id,account,submit_time,duration,gpus,gang_size,priority, got id,account,submit,duration,gpus,gang_size,priority",
		},
		{
			name:    "Case 2: no jobs",
			content: traceHeader,
			err:     "trace has no jobs",
		},
		{
			name:    "Case 3: missing column",
			content: traceHeader + "1,a,0,1,1,1\n",
			err:     "record on line 2: wrong number of fields",
		},
		{
			name:    "Case 4: job_id not positive",
			content: traceHeader + "0,a,0,1,1,1,0\n",
			err:     `line 2: job_id "0" must be a positive integer`,
		},
		{
			name:    "Case 5: duplicate job_id",
			content: traceHeader + "1,a,0,1,1,1,0\n2,a,1,1,1,1,0\n1,b,2,1,1,1,0\n",
			err:     "line 4: job_id 1 is already used on line 2",
		},
		{
			name:    "Case 6: negative submit_time",
			content: traceHeader + "1,a,-1,1,1,1,0\n",
			err:     `line 2: submit_time "-1" must be a number of seconds, zero or more`,
		},
		{
			name:    "Case 7: zero duration",
			content: traceHeader + "1,a,0,0,1,1,0\n",
			err:     `line 2: duration "0" must be a positive number of seconds`,
		},
		{
			name:    "Case 8: duration NaN",
			content: traceHeader + "1,a,0,NaN,1,1,0\n",
			err:     `line 2: duration "NaN" must be a positive number of seconds`,
		},
		{
			name:    "Case 9: fractional gpus",
			content: traceHeader + "1,a,0,1,1.5,1,0\n",
			err:     `line 2: gpus "1.5" must be a positive integer`,
		},
		{
			name:    "Case 9a: no gpus",
			content: traceHeader + "1,a,0,1,0,1,0\n",
			err:     `line 2: gpus "0" must be a positive integer`,
		},
		{
			name:    "Case 10: zero gang_size",
			content: traceHeader + "1,a,0,1,1,0,0\n",
			err:     `line 2: gang_size "0" must be a positive integer`,
		},
		{
			name:    "Case 11: priority not a number",
			content: traceHeader + "1,a,0,1,1,1,high\n",
			err:     `line 2: priority "high" must be an integer`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTrace(t, tc.content)
			_, err := readTrace(path)
			require.EqualError(t, err, path+": "+tc.err)
		})
	}

	_, err := readTrace(filepath.Join(t.TempDir(), "missing.csv"))
	require.ErrorContains(t, err, "failed to open trace: ")
}

func TestSubmitTraceFile(t *testing.T) {
	path := writeTrace(t, traceHeader+"2,research,0.200,120,8,2,100\n1,trading,0,60,1,1,0\n")
	newTask := func() *SubmitTraceTask {
		return &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	}

	require.EqualError(t, newTask().validate(map[string]interface{}{
		"refTaskId": "job",
		"file":      path,
		"classes":   []interface{}{map[string]interface{}{"name": "a"}},
	}), "SubmitTrace/trace: specify either classes or file, not both")
	require.EqualError(t, newTask().validate(map[string]interface{}{"refTaskId": "job", "file": path + ".bad"}),
		fmt.Sprintf("SubmitTrace/trace: failed to open trace: open %s.bad: no such file or directory", path))

	task := newTask()
	require.NoError(t, task.validate(map[string]interface{}{"refTaskId": "job", "file": path, "speedup": 2}))
	var (
		mu    sync.Mutex
		order []int
		got   = map[int]map[string]interface{}{}
	)
	task.submitJob = func(_ context.Context, id int, params map[string]interface{}) error {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, id)
		got[id] = params
		return nil
	}
	require.NoError(t, task.Exec(context.Background()))

	// Jobs keep their trace IDs and replay in submit order; -speedup halves the runtimes.
	require.Equal(t, []int{1, 2}, order)
	require.Equal(t, "30.000s", got[1]["runtime"])
	require.Equal(t, "research", got[2]["account"])
	require.Equal(t, 8, got[2]["gpus"])
	require.Equal(t, 2, got[2]["gangSize"])
	require.Equal(t, 100, got[2]["priority"])
	require.Equal(t, "60.000s", got[2]["runtime"])
	require.Len(t, got[1]["traceDigest"], 12)
	require.Equal(t, got[1]["traceDigest"], got[2]["traceDigest"])

	// The same jobs at an epoch offset are the same trace.
	later, err := readTrace(writeTrace(t, traceHeader+"2,research,1700000000.200,120,8,2,100\n1,trading,1700000000,60,1,1,0\n"))
	require.NoError(t, err)
	require.Equal(t, got[1]["traceDigest"], traceDigest(later))
}

func shapedClass(jobs int) traceClass {
	c := traceClass{Name: "t", Jobs: jobs, GPUs: []int{1}}
	c.Runtime.Mu, c.Runtime.Max = 1, 100
	return c
}

func TestGenerateTraceAccountSet(t *testing.T) {
	c := shapedClass(1000)
	c.AccountSet.Prefix, c.AccountSet.Count, c.AccountSet.MinJobs = "tenant-", 20, 5
	c.AccountSet.Distribution.Type, c.AccountSet.Distribution.Mu, c.AccountSet.Distribution.Sigma = "lognormal", 1.5, 0.8
	require.NoError(t, c.validateLoad())

	counts := map[string]int{}
	for _, j := range generateTrace([]traceClass{c}, 1) {
		counts[j.Account]++
	}
	require.Len(t, counts, 20)
	total := 0
	for name, n := range counts {
		require.GreaterOrEqual(t, n, 5, name)
		total += n
	}
	require.Equal(t, 1000, total)
	// The lognormal mode is exp(mu - sigma^2), about account 2.4, so the head outweighs the tail.
	head, tail := 0, 0
	for k := 1; k <= 5; k++ {
		head += counts[fmt.Sprintf("tenant-%02d", k)]
		tail += counts[fmt.Sprintf("tenant-%02d", 21-k)]
	}
	require.Greater(t, head, 3*tail)

	c.AccountSet.Distribution.Type = "uniform"
	counts = map[string]int{}
	for _, j := range generateTrace([]traceClass{c}, 1) {
		counts[j.Account]++
	}
	require.Equal(t, 50, counts["tenant-01"])
	require.Equal(t, 50, counts["tenant-20"])

	c.Jobs = 99
	require.Error(t, c.validateLoad(), "99 jobs cannot give 20 accounts 5 each")

	g := accountSet{Count: 10, MinJobs: 3}
	g.Distribution.Type = "gaussian"
	require.Equal(t, []int{3, 5, 9, 14, 19, 19, 14, 9, 5, 3}, g.split(100))

	c = shapedClass(100)
	c.AccountSet = g
	var order []string
	for _, j := range generateTrace([]traceClass{c}, 1) {
		order = append(order, j.Account)
	}
	require.False(t, sort.StringsAreSorted(order), "accounts arrive shuffled, not in blocks")
}

func TestValidateLoadErrors(t *testing.T) {
	for name, edit := range map[string]func(c *traceClass){
		"open-ended without arrivalInterval": func(c *traceClass) { c.Jobs = -1 },
		"accountSet without count":           func(c *traceClass) { c.AccountSet.Prefix = "a-" },
		"arrival without shape":              func(c *traceClass) { c.Arrival.Duration = 600 },
		"negative arrival stddev": func(c *traceClass) {
			c.Arrival.Shape, c.Arrival.Duration, c.Arrival.Stddev = "gaussian", 600, -1
		},
		"sigma without lognormal": func(c *traceClass) {
			c.AccountSet.Count = 2
			c.AccountSet.Distribution.Type, c.AccountSet.Distribution.Sigma = "gaussian", 1
		},
		"stddev without gaussian": func(c *traceClass) {
			c.AccountSet.Count = 2
			c.AccountSet.Distribution.Type, c.AccountSet.Distribution.Sigma = "lognormal", 1
			c.AccountSet.Distribution.Stddev = 1
		},
		"mean with the default uniform": func(c *traceClass) {
			c.AccountSet.Count, c.AccountSet.Distribution.Mean = 2, 1
		},
		"arrival stddev with uniform shape": func(c *traceClass) {
			c.Arrival.Shape, c.Arrival.Duration, c.Arrival.Stddev = "uniform", 600, 60
		},
		"weights that all underflow": func(c *traceClass) {
			c.AccountSet.Count = 2
			c.AccountSet.Distribution.Type, c.AccountSet.Distribution.Stddev = "gaussian", 0.01
		},
		"accounts without weights": func(c *traceClass) { c.Accounts = []weightedValue{{Name: "a"}, {Name: "b"}} },
		"negative account weight": func(c *traceClass) {
			c.Accounts = []weightedValue{{Name: "a", Weight: 1}, {Name: "b", Weight: -0.5}}
		},
	} {
		c := shapedClass(100)
		edit(&c)
		require.Error(t, c.validateLoad(), name)
	}

	c := shapedClass(100)
	zero := 0.0
	c.Arrival.Shape, c.Arrival.Duration, c.Arrival.Mean = "gaussian", 600, &zero
	require.NoError(t, c.validateLoad())
	jobs := generateTrace([]traceClass{c}, 1)
	require.Less(t, jobs[len(jobs)/2].Submit, 100.0, "mean 0 puts the peak at the window's start")
}

func TestGenerateTraceArrivalShape(t *testing.T) {
	c := shapedClass(2000)
	c.Start = 100
	c.Arrival.Shape, c.Arrival.Duration = "gaussian", 600
	require.NoError(t, c.validateLoad())

	middle := 0
	for _, j := range generateTrace([]traceClass{c}, 3) {
		require.GreaterOrEqual(t, j.Submit, 100.0)
		require.LessOrEqual(t, j.Submit, 700.0)
		if j.Submit > 300 && j.Submit < 500 {
			middle++
		}
	}
	// A third of the window around the mean holds about 68% of a gaussian, 33% of a uniform.
	require.Greater(t, middle, 1100)

	c.Arrival.Shape = "uniform"
	middle = 0
	last := 0.0
	for _, j := range generateTrace([]traceClass{c}, 3) {
		require.GreaterOrEqual(t, j.Submit, 100.0)
		require.LessOrEqual(t, j.Submit, 700.0)
		if j.Submit > 300 && j.Submit < 500 {
			middle++
		}
		last = math.Max(last, j.Submit)
	}
	require.InDelta(t, 667, middle, 100)
	require.Greater(t, last, 640.0, "a uniform shape fills the whole window")

	c.ArrivalInterval = 5
	require.Error(t, c.validateLoad(), "arrival and arrivalInterval conflict")
}

func TestSubmitTraceContinuous(t *testing.T) {
	task := &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	require.NoError(t, task.validate(map[string]interface{}{
		"refTaskId": "job",
		"speedup":   100,
		"classes": []interface{}{map[string]interface{}{
			"name": "steady", "jobs": -1, "arrivalInterval": 1, "gpus": []int{1}, "runtime": map[string]interface{}{"max": 10},
			"accountSet": map[string]interface{}{"prefix": "a-", "count": 3},
		}},
	}))
	var (
		mu       sync.Mutex
		accounts = map[string]bool{}
	)
	task.submitJob = func(ctx context.Context, _ int, params map[string]interface{}) error {
		mu.Lock()
		accounts[params["account"].(string)] = true
		mu.Unlock()
		// A Create still in flight at Ctrl+C must not fail the run.
		time.Sleep(20 * time.Millisecond)
		return ctx.Err()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, task.Exec(ctx), ErrStopped)
	require.Equal(t, map[string]bool{"a-1": true, "a-2": true, "a-3": true}, accounts)
}

func TestSubmitTraceHungCreateTimesOut(t *testing.T) {
	defer func(d time.Duration) { createTimeout = d }(createTimeout)
	createTimeout = 100 * time.Millisecond

	task := &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	require.NoError(t, task.validate(map[string]interface{}{
		"refTaskId": "job",
		"speedup":   100,
		"classes": []interface{}{map[string]interface{}{
			"name": "steady", "jobs": -1, "arrivalInterval": 1, "gpus": []int{1}, "runtime": map[string]interface{}{"max": 10},
		}},
	}))
	// A hung API server answers only when the request's context ends.
	task.submitJob = func(ctx context.Context, _ int, _ map[string]interface{}) error {
		<-ctx.Done()
		return ctx.Err()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	require.ErrorIs(t, task.Exec(ctx), context.DeadlineExceeded)
	require.Less(t, time.Since(start), 5*time.Second, "Ctrl+C returns once the in-flight Creates time out")
}

func TestFairShareWeights(t *testing.T) {
	newTask := func() *SubmitTraceTask {
		return &SubmitTraceTask{BaseTask: BaseTask{taskType: TaskSubmitTrace, taskID: "trace"}}
	}
	classes := []interface{}{map[string]interface{}{"name": "a", "jobs": 4, "arrivalInterval": 1,
		"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60},
		"accounts": []interface{}{map[string]interface{}{"name": "research", "weight": 1}}},
		map[string]interface{}{"name": "b", "jobs": 4, "arrivalInterval": 1,
			"gpus": []int{1}, "runtime": map[string]interface{}{"max": 60},
			"accountSet": map[string]interface{}{"prefix": "tenant-", "count": 2}}}
	params := func(weights map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"refTaskId": "job", "classes": classes, "fairShareWeights": weights}
	}

	require.NoError(t, newTask().validate(params(map[string]interface{}{"research": 2, "tenant-2": 0.5})))
	// Map order changes from run to run; the error names the first unknown account in sorted order.
	for range 20 {
		require.EqualError(t, newTask().validate(params(map[string]interface{}{"research": 2, "trading-x": 1, "reserch": 1})),
			`SubmitTrace/trace: fairShareWeights names account "reserch", which no class or file lists`)
	}
	for _, w := range []float64{0, -1, math.NaN(), math.Inf(1), 1.000001e6, 0.99e-6} {
		require.EqualError(t, newTask().validate(params(map[string]interface{}{"tenant-1": w})),
			fmt.Sprintf(`SubmitTrace/trace: fairShareWeights gives account "tenant-1" weight %g; it must be a number from 0.000001 to 1000000`, w))
	}
	require.NoError(t, newTask().validate(params(map[string]interface{}{"research": 1e6, "tenant-1": 1e-6})))

	path := writeTrace(t, traceHeader+"2,research,0.200,120,8,2,100\n1,trading,0,60,1,1,0\n")
	require.EqualError(t, newTask().validate(map[string]interface{}{"refTaskId": "job", "file": path,
		"fairShareWeights": map[string]interface{}{"tenant-1": 1}}),
		`SubmitTrace/trace: fairShareWeights names account "tenant-1", which no class or file lists`)
	task := newTask()
	require.NoError(t, task.validate(map[string]interface{}{"refTaskId": "job", "file": path,
		"fairShareWeights": map[string]interface{}{"research": 3}}))
	var mu sync.Mutex
	got := map[int]interface{}{}
	task.submitJob = func(_ context.Context, id int, params map[string]interface{}) error {
		mu.Lock()
		defer mu.Unlock()
		got[id] = params["fairShareWeight"]
		return nil
	}
	require.NoError(t, task.Exec(context.Background()))
	require.Equal(t, map[int]interface{}{1: 1.0, 2: 3.0}, got, "an account not listed weighs 1")
}
