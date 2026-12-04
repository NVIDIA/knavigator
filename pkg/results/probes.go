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
	"path/filepath"
	"time"
)

// Probe is one entry of probes.json: a capability probe that the run ended, its parameters, and
// the end of its evidence window. The JSON names and types are those of verdict.Probe in the
// Scheduling Capabilities Suite (pkg/verdict/evaluate.go), so the Suite's readers accept the file.
type Probe struct {
	Capability string          `json:"capability"`
	Params     json.RawMessage `json:"params"`
	WindowEnd  time.Time       `json:"window_end"`
}

// SetProbes records the probes that the run ended, in the order they ended, for probes.json.
// Without it, probes.json is an empty list.
func (r *Recorder) SetProbes(probes []Probe) {
	r.probes = probes
}

// probeList is the content of probes.json. It is an empty list, not null, when no probe ended,
// because the Suite reads an empty list as a run that ended no probe.
func (r *Recorder) probeList() []Probe {
	if r.probes == nil {
		return []Probe{}
	}
	return r.probes
}

// closeEventLog closes events.jsonl and writes probes.json next to it. Finish and Abort both close
// the log this way, so a run that stops early keeps the probes that ended before, as in the Suite.
// It returns the two errors apart, because Finish continues after an error of events.jsonl but
// stops after an error of probes.json.
func (r *Recorder) closeEventLog() (eventsErr, probesErr error) {
	if r.eventLog == nil {
		return nil, nil
	}
	eventsErr = r.eventLog.close()
	if err := writeJSON(filepath.Join(r.eventLog.dir, "probes.json"), r.probeList()); err != nil {
		probesErr = fmt.Errorf("cannot write probes.json: %w", err)
	}
	return eventsErr, probesErr
}
