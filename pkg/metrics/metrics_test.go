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

package metrics

import (
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// New registers the gauges with the default registry, which panics on a
// second registration, so it runs once per test binary.
var newOnce sync.Once

// setupGauges calls New with one node label, "zone", on first use, then
// removes every series, so each test sees only its own. Tests that use it
// must not run in parallel.
func setupGauges(t *testing.T) {
	t.Helper()
	newOnce.Do(func() { New([]string{"zone"}) })
	nodeResourceRequests.Reset()
	nodeResourceLimits.Reset()
	nodeResourceOccupancy.Reset()
	reported = map[string][]string{}
}

// family returns the named metric family from the default registry, or nil.
func family(t *testing.T, name string) *dto.MetricFamily {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, mf := range families {
		if mf.GetName() == name {
			return mf
		}
	}
	return nil
}

// series returns the value of each series of the named gauge, keyed by its
// labels as "name=value" pairs joined with ",", in label name order.
func series(t *testing.T, name string) map[string]float64 {
	t.Helper()
	got := map[string]float64{}
	mf := family(t, name)
	if mf == nil {
		return got
	}
	for _, m := range mf.GetMetric() {
		pairs := make([]string, 0, len(m.GetLabel()))
		for _, lp := range m.GetLabel() {
			pairs = append(pairs, lp.GetName()+"="+lp.GetValue())
		}
		got[strings.Join(pairs, ",")] = m.GetGauge().GetValue()
	}
	return got
}

func TestNew(t *testing.T) {
	setupGauges(t)

	testCases := []struct {
		name  string
		gauge *prometheus.GaugeVec
		help  string
	}{
		{
			name:  "node_resource_requests",
			gauge: nodeResourceRequests,
			help:  "Gauge of node resource requests.",
		},
		{
			name:  "node_resource_limits",
			gauge: nodeResourceLimits,
			help:  "Gauge of node resource limits.",
		},
		{
			name:  "node_resource_occupancy",
			gauge: nodeResourceOccupancy,
			help:  "Occupancy percentage of node resource.",
		},
	}

	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// The node label names given to New follow "node" and "resource".
			tc.gauge.WithLabelValues("node-1", "cpu", "zone-a").Set(float64(i + 1))

			mf := family(t, tc.name)
			require.NotNil(t, mf, "%s is not registered", tc.name)
			require.Equal(t, tc.help, mf.GetHelp())
			require.Equal(t, dto.MetricType_GAUGE, mf.GetType())
			require.Equal(t, map[string]float64{
				"node=node-1,resource=cpu,zone=zone-a": float64(i + 1),
			}, series(t, tc.name))
		})
	}
}
