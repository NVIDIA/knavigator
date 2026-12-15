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

package topology

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const model = `
switches:
  core:
    labels: {topology.kubernetes.io/region: east}
    switches: [spine]
  spine:
    labels: {topology.kubernetes.io/zone: z1}
    switches: [leaf-a, leaf-b]
blocks:
- switch: leaf-a
  nodes: ["n[08-10]"]
  annotations:
    accelerator.topology.test/domain: d1
    accelerator.topology.test/sub-domain: rack1
- switch: leaf-b
  nodes: ["n[1,3]", Big_Host]
  annotations:
    accelerator.topology.test/domain: d1
    accelerator.topology.test/sub-domain: rack2
- nodes: [lone]
  labels: {example.com/pool: spare}
`

func TestParse(t *testing.T) {
	m, err := Parse([]byte(model), "model.yaml")
	require.NoError(t, err)

	var names []string
	for _, h := range m.Hosts {
		names = append(names, h.Name)
	}
	require.Equal(t, []string{"n08", "n09", "n10", "n1", "n3", "big-host", "lone"}, names, "file order, as node names")

	host := m.Hosts[5]
	require.Equal(t, map[string]string{
		"topology.kubernetes.io/region":                 "east",
		"topology.kubernetes.io/zone":                   "z1",
		"kwok.x-k8s.io/node":                            "fake",
		"accelerator.topograph.run/domain":              "d1",
		"accelerator.topograph.run/sub-domain":          "rack2",
		"fabric.topograph.run/tier-0":                   "leaf-b",
		"fabric.topograph.run/tier-1":                   "spine",
		"fabric.topograph.run/tier-2":                   "core",
		"topology.knavigator.nvidia.com/domain":         "0",
		"topology.knavigator.nvidia.com/domain-node":    "5",
		"topology.knavigator.nvidia.com/subdomain":      "1",
		"topology.knavigator.nvidia.com/subdomain-node": "2",
		"topology.knavigator.nvidia.com/tier0":          "1",
		"topology.knavigator.nvidia.com/tier0-node":     "2",
		"topology.knavigator.nvidia.com/tier1":          "0",
		"topology.knavigator.nvidia.com/tier1-node":     "5",
		"topology.knavigator.nvidia.com/tier2":          "0",
		"topology.knavigator.nvidia.com/tier2-node":     "5",
	}, host.Labels)
	require.Equal(t, map[string]string{
		"accelerator.topology.test/domain":     "d1",
		"accelerator.topology.test/sub-domain": "rack2",
		"topograph.run/instance":               "i-Big_Host",
		"topograph.run/region":                 "east",
	}, host.Annotations)
	require.Equal(t, map[string]string{
		"domain": "d1", "subdomain": "rack2", "tier0": "leaf-b", "tier1": "spine", "tier2": "core",
	}, host.Values)

	// A host outside the tree and the domains gets the default region and nothing else.
	require.Equal(t, map[string]string{
		"topology.kubernetes.io/region": "none",
		"kwok.x-k8s.io/node":            "fake",
		"example.com/pool":              "spare",
	}, m.Hosts[6].Labels)
	require.Empty(t, m.Hosts[6].Values)

	require.Equal(t, map[string]string{
		"topology_nodes":            "7",
		"topology_domain_groups":    "1",
		"topology_domain_size":      "6",
		"topology_subdomain_groups": "2",
		"topology_subdomain_size":   "3",
		"topology_tier0_groups":     "2",
		"topology_tier0_size":       "3",
		"topology_tier1_groups":     "1",
		"topology_tier1_size":       "6",
		"topology_tier2_groups":     "1",
		"topology_tier2_size":       "6",
	}, m.Vars())
}

func TestParseErrors(t *testing.T) {
	for name, tc := range map[string]struct{ model, err string }{
		"no blocks":      {"switches: {}\n", "no blocks"},
		"unknown switch": {"blocks:\n- {switch: s1, nodes: [n1]}\n", `unknown switch "s1"`},
		"duplicate":      {"blocks:\n- {nodes: [n1]}\n- {nodes: [n1]}\n", `node "n1" belongs to more than one capacity block`},
		"same name":      {"blocks:\n- {nodes: [N1, n1]}\n", `nodes "N1" and "n1" both become node name "n1"`},
		"bad label key":  {"blocks:\n- {nodes: [n1], labels: {\"a b\": x}}\n", `node "n1": label key "a b"`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.model), "model.yaml")
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// The example models in the repository must load.
func TestExamples(t *testing.T) {
	files, err := filepath.Glob("../../resources/topology/*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		_, err := Load(file)
		require.NoError(t, err, file)
	}
}
