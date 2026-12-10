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
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"
	log "k8s.io/klog/v2"
)

// suiteProbe copies the Scheduling Capabilities Suite's verdict.Probe (pkg/verdict/evaluate.go at
// e5968b1). The Suite's ReadProbes decodes probes.json into a list of them.
type suiteProbe struct {
	Capability string          `json:"capability"`
	Params     json.RawMessage `json:"params"`
	WindowEnd  time.Time       `json:"window_end"`
}

// readProbes reads probes.json as the Suite's ReadProbes does, which rejects unknown fields, so it is
// stricter than readJSON on purpose.
func readProbes(t *testing.T, path string) []suiteProbe {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a file the test wrote under t.TempDir
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var probes []suiteProbe
	require.NoError(t, dec.Decode(&probes))
	return probes
}

// Finish writes the probes that the run ended to probes.json, in order, in the Suite's format.
func TestFinishWritesProbes(t *testing.T) {
	fastPoll(t)
	rec, _, dir := startEventLog(t)
	end := time.Date(2026, 12, 2, 10, 1, 40, 123456789, time.UTC)
	rec.SetProbes([]Probe{
		{Capability: "gang", Params: json.RawMessage(`{"jobs":["gang-a","gang-b"],"size":2,"grace_sec":5}`), WindowEnd: end},
		{Capability: "gang-control", Params: json.RawMessage(`{"jobs":["gang-a"],"size":2,"grace_sec":5}`), WindowEnd: end.Add(time.Minute)},
	})
	require.NoError(t, rec.Finish(context.Background(), dir, time.Minute, nil, 1, 0, DefaultBSLDFloor))

	got := readProbes(t, filepath.Join(dir, "probes.json"))
	require.Len(t, got, 2)
	require.Equal(t, "gang", got[0].Capability)
	require.JSONEq(t, `{"jobs":["gang-a","gang-b"],"size":2,"grace_sec":5}`, string(got[0].Params))
	require.True(t, end.Equal(got[0].WindowEnd), "window_end keeps its nanoseconds")
	require.Equal(t, "gang-control", got[1].Capability)
	require.True(t, end.Add(time.Minute).Equal(got[1].WindowEnd))
}

// A run that ends no probe writes an empty list, not null, which the Suite reads as a run with no
// probe.
func TestFinishWritesAnEmptyProbeList(t *testing.T) {
	fastPoll(t)
	rec, _, dir := startEventLog(t)
	require.NoError(t, rec.Finish(context.Background(), dir, time.Minute, nil, 1, 0, DefaultBSLDFloor))

	data, err := os.ReadFile(filepath.Join(dir, "probes.json")) // #nosec G304 -- a file the test wrote under t.TempDir
	require.NoError(t, err)
	require.Equal(t, "[]\n", string(data))
}

// Start removes a probes.json of an earlier run, so the events.jsonl of this run is never read with
// the probes of another run, even when the process is killed before Finish or Abort.
func TestStartRemovesStaleProbes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kueue-1")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	stale := filepath.Join(dir, "probes.json")
	require.NoError(t, os.WriteFile(stale, []byte(`[{"capability":"gang"}]`), 0o600))

	rec, err := Start(context.Background(), fake.NewSimpleClientset(), HarnessOptions{Dir: dir})
	require.NoError(t, err)
	require.NoFileExists(t, stale)
	rec.Abort()
	require.Empty(t, readProbes(t, stale), "Abort writes the probes of this run, none")
}

// When Finish cannot write probes.json, it returns the error and writes no manifest.json, because a
// directory with manifest.json must hold a complete set, and the Suite cannot read events.jsonl
// without probes.json.
func TestFinishStopsWhenProbesFail(t *testing.T) {
	fastPoll(t)
	rec, _, dir := startEventLog(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "probes.json", "block"), 0o750))

	err := rec.Finish(context.Background(), dir, time.Minute, nil, 1, 0, DefaultBSLDFloor)
	require.ErrorContains(t, err, "cannot write probes.json")
	require.NoFileExists(t, filepath.Join(dir, "manifest.json"))
	require.NoFileExists(t, filepath.Join(dir, "results.json"))
	require.FileExists(t, filepath.Join(dir, "events.jsonl"))
}

// A run that stops early keeps the probes that ended before it stopped, as the Suite does: Abort
// writes probes.json next to events.jsonl, and no manifest.json.
func TestAbortWritesProbes(t *testing.T) {
	rec, _, dir := startEventLog(t)
	end := time.Date(2026, 12, 2, 10, 1, 40, 0, time.UTC)
	rec.SetProbes([]Probe{{Capability: "gang", Params: json.RawMessage(`{"jobs":["gang-a"],"size":2,"grace_sec":5}`), WindowEnd: end}})
	rec.Abort()

	got := readProbes(t, filepath.Join(dir, "probes.json"))
	require.Len(t, got, 1)
	require.Equal(t, "gang", got[0].Capability)
	require.True(t, end.Equal(got[0].WindowEnd))
	require.FileExists(t, filepath.Join(dir, "events.jsonl"))
	require.NoFileExists(t, filepath.Join(dir, "manifest.json"))
}

// When Abort cannot write probes.json, it logs that error on its own line, apart from events.jsonl.
func TestAbortLogsTheProbesError(t *testing.T) {
	logs := captureLog(t)
	rec, _, dir := startEventLog(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "probes.json", "block"), 0o750))

	rec.Abort()

	log.Flush()
	require.Regexp(t, `(?m)^E.*"Results: cannot finish probes\.json" err=(<\n\t|")cannot write probes\.json: `, logs.String())
	require.NotContains(t, logs.String(), "cannot finish events.jsonl")
	require.FileExists(t, filepath.Join(dir, "events.jsonl"))
}
