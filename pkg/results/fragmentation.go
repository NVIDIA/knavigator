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

// Fragmentation shows where the free GPUs were; large jobs cannot use those on partly used nodes.
type Fragmentation struct {
	// FragmentedGPUHours is free GPU time on nodes that were partly in use.
	FragmentedGPUHours float64 `json:"fragmented_gpu_hours"`
	// GPUFragmentation is FragmentedGPUHours over all free GPU time; null when no GPU was free.
	GPUFragmentation *float64 `json:"gpu_fragmentation"`
	// GPUFragmentationLargestPod is the share of free GPU time on nodes with fewer free GPUs than the
	// largest pod requests, so that pod could not run there; null when no GPU was free.
	GPUFragmentationLargestPod *float64 `json:"gpu_fragmentation_largest_pod"`
	// FreeNodesMean is the time-weighted mean number of nodes with every GPU free.
	FreeNodesMean float64 `json:"free_nodes_mean"`
	// NodesByFreeGPUs breaks the nodes of each size down by their free GPU count; absent when the
	// window is empty or no node has GPUs.
	NodesByFreeGPUs []NodeSize `json:"nodes_by_free_gpus,omitempty"`
	// StrandedGPUHours is free GPU time, while pods waited, on nodes with fewer free GPUs than the
	// smallest waiting pod requests.
	StrandedGPUHours float64 `json:"stranded_gpu_hours"`
	// GPUFragmentationRack is the share of free GPU time in racks with a GPU in use, so a job that
	// needs a whole rack could not run there; null without -results.rack-label or when no GPU in a
	// rack was free.
	GPUFragmentationRack *float64 `json:"gpu_fragmentation_rack"`
}

// NodeSize is one node size: its node count and how many of them had each free GPU count.
type NodeSize struct {
	NodeGPUs int `json:"node_gpus"`
	Nodes    int `json:"nodes"`
	// ByFree has one row per free GPU count, from all free down to none.
	ByFree []FreeCount `json:"by_free"`
}

// FreeCount is the time-weighted mean number of nodes with FreeGPUs free.
type FreeCount struct {
	FreeGPUs  int     `json:"free_gpus"`
	NodesMean float64 `json:"nodes_mean"`
}

// fragmentation sweeps the window from first to last. nodes maps each node to its allocatable GPUs;
// pods on a node missing from it are left out.
func fragmentation(pods []Pod, nodes map[string]float64, first, last time.Time) Fragmentation {
	return fragmentationHeld(pods, nodes, nil, first, last)
}

// fragmentationHeld is fragmentation with held GPUs per node in use for the whole window, such as
// those of pods from before the run.
func fragmentationHeld(pods []Pod, nodes, held map[string]float64, first, last time.Time) Fragmentation {
	var out Fragmentation
	if !last.After(first) || len(nodes) == 0 {
		return out
	}
	type change struct {
		t    time.Time
		node string
		gpus float64
	}
	var changes []change
	var largest float64
	for _, p := range pods {
		largest = math.Max(largest, p.GPUs)
		if p.Scheduled.IsZero() || p.Node == "" {
			continue
		}
		if _, ok := nodes[p.Node]; !ok {
			continue
		}
		fin := p.Finished
		if fin.IsZero() || fin.After(last) {
			fin = last
		}
		if fin.After(p.Scheduled) {
			changes = append(changes, change{p.Scheduled, p.Node, p.GPUs}, change{fin, p.Node, -p.GPUs})
		}
	}
	sort.Slice(changes, func(a, b int) bool { return changes[a].t.Before(changes[b].t) })

	// Running totals over all nodes: free GPUs, free GPUs on partly used nodes, free GPUs too few for
	// the largest pod, and nodes with every GPU free. A node adds its share again after each change.
	used := map[string]float64{}
	for node, g := range held {
		used[node] = g
	}
	var free, fragmented, small float64
	freeNodes := 0
	share := func(node string, sign float64) {
		if nodes[node] <= 0 {
			return
		}
		f := math.Max(nodes[node]-used[node], 0)
		free += sign * f
		if f < largest {
			small += sign * f
		}
		switch {
		case f >= nodes[node]:
			freeNodes += int(sign)
		case f > 0:
			fragmented += sign * f
		}
	}
	for node := range nodes {
		share(node, 1)
	}

	// Seconds each node size spent at each free count, credited to a node when it changes. Zero-GPU
	// nodes land in size 0, which nodeSizes leaves out.
	since := map[string]time.Time{}
	sizeSec := map[int][]float64{}
	credit := func(node string, until time.Time) {
		// A placement before the window, as with a skewed clock, counts from the window start.
		if until.Before(first) {
			until = first
		}
		size := int(math.Round(nodes[node]))
		if sizeSec[size] == nil {
			sizeSec[size] = make([]float64, size+1)
		}
		f := int(math.Round(math.Max(nodes[node]-used[node], 0)))
		start, ok := since[node]
		if !ok {
			start = first
		}
		sizeSec[size][f] += until.Sub(start).Seconds()
		since[node] = until
	}

	var freeSec, fragmentedSec, smallSec, freeNodeSec float64
	prev := first
	hold := func(until time.Time) {
		if dt := until.Sub(prev).Seconds(); dt > 0 {
			freeSec += free * dt
			fragmentedSec += fragmented * dt
			smallSec += small * dt
			freeNodeSec += float64(freeNodes) * dt
			prev = until
		}
	}
	for _, c := range changes {
		hold(c.t)
		share(c.node, -1)
		credit(c.node, c.t)
		used[c.node] += c.gpus
		share(c.node, 1)
	}
	hold(last)
	// In name order, so the float sums and the output are the same for the same input.
	names := make([]string, 0, len(nodes))
	for node := range nodes {
		names = append(names, node)
	}
	sort.Strings(names)
	for _, node := range names {
		credit(node, last)
	}

	out.FragmentedGPUHours = fragmentedSec / 3600
	if freeSec > 0 {
		f := fragmentedSec / freeSec
		out.GPUFragmentation = &f
		g := smallSec / freeSec
		out.GPUFragmentationLargestPod = &g
	}
	out.FreeNodesMean = freeNodeSec / last.Sub(first).Seconds()
	out.NodesByFreeGPUs = nodeSizes(nodes, sizeSec, last.Sub(first).Seconds())
	out.StrandedGPUHours = strandedGPUHours(pods, nodes, held, first, last)
	return out
}

// strandedGPUHours sweeps placements and waiting pods together. A pod waits from its creation until
// it is placed, or until it ends if it never was. held GPUs are in use for the whole window.
func strandedGPUHours(pods []Pod, nodes, held map[string]float64, first, last time.Time) float64 {
	type change struct {
		t    time.Time
		node string  // empty for a waiting pod
		gpus float64 // GPUs placed or released on node, or the request of a waiting pod
		wait int     // +1 when a pod starts waiting and -1 when it stops
	}
	until := func(t time.Time) time.Time {
		if t.IsZero() || t.After(last) {
			return last
		}
		return t
	}
	var changes []change
	for _, p := range pods {
		if p.GPUs <= 0 {
			continue
		}
		stop := p.Scheduled
		if stop.IsZero() {
			stop = until(p.Finished)
		}
		if stop.After(p.Created) {
			changes = append(changes, change{t: p.Created, gpus: p.GPUs, wait: 1}, change{t: stop, gpus: p.GPUs, wait: -1})
		}
		if _, ok := nodes[p.Node]; ok && !p.Scheduled.IsZero() {
			if fin := until(p.Finished); fin.After(p.Scheduled) {
				changes = append(changes, change{t: p.Scheduled, node: p.Node, gpus: p.GPUs}, change{t: fin, node: p.Node, gpus: -p.GPUs})
			}
		}
	}
	sort.Slice(changes, func(a, b int) bool { return changes[a].t.Before(changes[b].t) })

	used := map[string]float64{}
	for node, g := range held {
		used[node] = g
	}
	// free counts the nodes by their free GPUs, so a step reads a few counts instead of every node.
	free := map[float64]int{}
	for node, capacity := range nodes {
		free[capacity-used[node]]++
	}
	waiting := map[float64]int{}
	stranded := func() float64 {
		smallest := math.Inf(1)
		for g, n := range waiting {
			if n > 0 {
				smallest = math.Min(smallest, g)
			}
		}
		if math.IsInf(smallest, 1) {
			return 0
		}
		var gpus float64
		for f, n := range free {
			if f > 0 && f < smallest {
				gpus += f * float64(n)
			}
		}
		return gpus
	}
	var gpuSeconds float64
	prev := first
	hold := func(t time.Time) {
		if t.After(last) {
			t = last
		}
		if dt := t.Sub(prev).Seconds(); dt > 0 {
			gpuSeconds += stranded() * dt
			prev = t
		}
	}
	for _, c := range changes {
		hold(c.t)
		if c.wait != 0 {
			waiting[c.gpus] += c.wait
		} else {
			free[nodes[c.node]-used[c.node]]--
			used[c.node] += c.gpus
			free[nodes[c.node]-used[c.node]]++
		}
	}
	hold(last)
	return gpuSeconds / 3600
}

// rackFragmentation sweeps the window like fragmentation, per rack. racks maps nodes to racks;
// nodes without a rack are left out. held GPUs are in use for the whole window.
func rackFragmentation(pods []Pod, nodes, held map[string]float64, racks map[string]string, first, last time.Time) *float64 {
	if !last.After(first) || len(racks) == 0 {
		return nil
	}
	type change struct {
		t    time.Time
		node string
		gpus float64
	}
	var changes []change
	for _, p := range pods {
		if _, ok := racks[p.Node]; !ok || p.Scheduled.IsZero() {
			continue
		}
		fin := p.Finished
		if fin.IsZero() || fin.After(last) {
			fin = last
		}
		if fin.After(p.Scheduled) {
			changes = append(changes, change{p.Scheduled, p.Node, p.GPUs}, change{fin, p.Node, -p.GPUs})
		}
	}
	sort.Slice(changes, func(a, b int) bool { return changes[a].t.Before(changes[b].t) })

	// Running totals: free GPUs per rack, counted per node so a node with more in use than it has adds
	// none, nodes in use per rack, and free GPUs over all racks and over racks in use. A node and its
	// rack add their share again after each change.
	used := map[string]float64{}
	free, inUse := map[string]float64{}, map[string]int{}
	var freeAll, fragmentedAll float64
	share := func(node string, sign float64) {
		rack := racks[node]
		freeAll -= free[rack]
		if inUse[rack] > 0 {
			fragmentedAll -= free[rack]
		}
		free[rack] += sign * math.Max(nodes[node]-used[node], 0)
		if used[node] > 0 {
			inUse[rack] += int(sign)
		}
		freeAll += free[rack]
		if inUse[rack] > 0 {
			fragmentedAll += free[rack]
		}
	}
	for node := range racks {
		used[node] = held[node]
		share(node, 1)
	}
	var freeSec, fragmentedSec float64
	prev := first
	hold := func(until time.Time) {
		if dt := until.Sub(prev).Seconds(); dt > 0 {
			freeSec += freeAll * dt
			fragmentedSec += fragmentedAll * dt
			prev = until
		}
	}
	for _, c := range changes {
		hold(c.t)
		share(c.node, -1)
		used[c.node] += c.gpus
		share(c.node, 1)
	}
	hold(last)
	if freeSec == 0 {
		return nil
	}
	f := fragmentedSec / freeSec
	return &f
}

// nodeSizes turns the seconds each node size spent at each free count into rows, largest size and
// most free first, with every count from all free down to none.
func nodeSizes(nodes map[string]float64, sizeSec map[int][]float64, window float64) []NodeSize {
	count := sizeCounts(nodes)
	sizes := make([]int, 0, len(count))
	for size := range count {
		sizes = append(sizes, size)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(sizes)))
	out := make([]NodeSize, 0, len(sizes))
	for _, size := range sizes {
		row := NodeSize{NodeGPUs: size, Nodes: count[size], ByFree: make([]FreeCount, 0, size+1)}
		for f := size; f >= 0; f-- {
			row.ByFree = append(row.ByFree, FreeCount{FreeGPUs: f, NodesMean: sizeSec[size][f] / window})
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// sizeCounts counts the nodes with GPUs by size, rounded to whole GPUs. nodes_by_free_gpus in
// results.json and fleet.gpus_per_node in manifest.json both use it, so the two agree.
func sizeCounts(nodes map[string]float64) map[int]int {
	count := map[int]int{}
	for _, g := range nodes {
		if g > 0 {
			count[int(math.Round(g))]++
		}
	}
	return count
}
