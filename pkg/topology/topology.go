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

// Package topology turns a topograph model file into virtual nodes. Topograph itself reads the
// model and computes the node labels, so any scheduler sees what topograph sets on a real cluster
// of the same shape.
package topology

import (
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/topograph/pkg/engines/k8s"
	"github.com/dsx-ai-factory/topograph/pkg/models"
	tgtopology "github.com/dsx-ai-factory/topograph/pkg/topology"
	"k8s.io/apimachinery/pkg/util/validation"
)

// LabelIndexBase plus a level name holds the host's group number at that level, and plus
// "<level>-node" its position in the group. Workflows select by number, so they fit any model.
const LabelIndexBase = "topology.knavigator.nvidia.com/"

// Host is one node of the model, in file order.
// The JSON form is the virtual-nodes chart's hosts entry.
type Host struct {
	Name string `json:"name"`
	// Labels holds the model's labels, topograph's topology labels and the index labels.
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations holds the model's annotations and topograph's instance and region.
	Annotations map[string]string `json:"annotations,omitempty"`
	// Values are the names a node's labels and annotations can use: domain, subdomain,
	// and tier0 for the switch nearest the host, tier1 above it, and so on.
	Values map[string]string `json:"values,omitempty"`
}

// Level is one way to group hosts: domain, subdomain, tier0, tier1...
type Level struct {
	Name string
	// Sizes holds the host count of each group, by group number.
	Sizes []int
}

// Model is a loaded topology.
type Model struct {
	Hosts  []Host
	Levels []Level
	tiers  int
}

// Load reads and checks a model file.
func Load(path string) (*Model, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the operator names the model with -topology or in a workflow
	if err != nil {
		return nil, err
	}
	m, err := Parse(data, path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Parse builds a model from file data; name appears in errors.
func Parse(data []byte, name string) (*Model, error) {
	model, err := models.NewModelFromData(data, name)
	if err != nil {
		return nil, err
	}
	graph, _ := model.ToGraph(nil)
	keys := k8s.NewTopologyLabelKeys(nil, "")
	labels, err := k8s.NewTopologyLabeler(keys).BuildNodeLabels(graph)
	if err != nil {
		return nil, err
	}

	// Blocks keep the file's order, which numbers the groups.
	var hostNames []string
	for _, block := range model.CapacityBlocks {
		hostNames = append(hostNames, block.Nodes...)
	}
	if len(hostNames) == 0 {
		return nil, fmt.Errorf("no blocks")
	}

	m := &Model{}
	nodeNames := map[string]string{}
	for _, hostName := range hostNames {
		node := model.Nodes[hostName]
		name := nodeName(hostName)
		if other, ok := nodeNames[name]; ok {
			return nil, fmt.Errorf("nodes %q and %q both become node name %q", other, hostName, name)
		}
		nodeNames[name] = hostName

		host := Host{
			Name:        name,
			Labels:      maps.Clone(node.Labels),
			Annotations: map[string]string{},
			Values:      map[string]string{},
		}
		maps.Copy(host.Annotations, node.Annotations)
		maps.Copy(host.Labels, labels[hostName])
		// As topograph's kwok-nodes marks its nodes.
		host.Labels["kwok.x-k8s.io/node"] = "fake"
		host.Annotations[tgtopology.KeyNodeInstance] = models.InstanceID(hostName)
		host.Annotations[tgtopology.KeyNodeRegion] = node.Labels[models.LabelTopologyRegion]

		// Values are topograph's label values, which it hashes when a name is not a valid value.
		tl := labels[hostName]
		for name, key := range map[string]string{"domain": keys.XclrDomainKey(), "subdomain": keys.XclrSubDomainKey()} {
			if val, ok := tl[key]; ok {
				host.Values[name] = val
			}
		}
		for tier := 0; len(tl[keys.FabricKey(tier)]) != 0; tier++ {
			host.Values["tier"+strconv.Itoa(tier)] = tl[keys.FabricKey(tier)]
			m.tiers = max(m.tiers, tier+1)
		}

		for key, val := range host.Labels {
			if errs := validation.IsQualifiedName(key); len(errs) != 0 {
				return nil, fmt.Errorf("node %q: label key %q: %s", hostName, key, errs[0])
			}
			if errs := validation.IsValidLabelValue(val); len(errs) != 0 {
				return nil, fmt.Errorf("node %q: label %s=%q: %s", hostName, key, val, errs[0])
			}
		}
		m.Hosts = append(m.Hosts, host)
	}

	m.number()
	return m, nil
}

// number gives each group a number in order of its first host, and each host its position in the group.
func (m *Model) number() {
	levels := []string{"domain", "subdomain"}
	for tier := 0; tier < m.tiers; tier++ {
		levels = append(levels, "tier"+strconv.Itoa(tier))
	}

	for _, level := range levels {
		groups := map[string]int{}
		var sizes []int
		for _, host := range m.Hosts {
			group := host.Values[level]
			if len(group) == 0 {
				continue
			}
			// Sub-domain names need only be unique within their domain.
			if level == "subdomain" {
				group = host.Values["domain"] + "/" + group
			}
			id, ok := groups[group]
			if !ok {
				id = len(sizes)
				groups[group] = id
				sizes = append(sizes, 0)
			}
			host.Labels[LabelIndexBase+level] = strconv.Itoa(id)
			host.Labels[LabelIndexBase+level+"-node"] = strconv.Itoa(sizes[id])
			sizes[id]++
		}
		if len(sizes) != 0 {
			m.Levels = append(m.Levels, Level{Name: level, Sizes: sizes})
		}
	}
}

// Vars are workflow variables that describe the model: topology_nodes, and for each level
// topology_<level>_groups and topology_<level>_size, the host count of group 0.
func (m *Model) Vars() map[string]string {
	vars := map[string]string{"topology_nodes": strconv.Itoa(len(m.Hosts))}
	for _, level := range m.Levels {
		vars["topology_"+level.Name+"_groups"] = strconv.Itoa(len(level.Sizes))
		vars["topology_"+level.Name+"_size"] = strconv.Itoa(level.Sizes[0])
	}
	return vars
}

// nodeName turns a model hostname into a Kubernetes node name as topograph's kwok-nodes does.
// Topograph keeps that function internal, so it is repeated here.
func nodeName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	normalized := strings.Trim(b.String(), "-.")
	if len(normalized) == 0 {
		normalized = "node"
	}
	if len(normalized) <= 253 {
		return normalized
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(normalized))
	suffix := fmt.Sprintf("-%x", h.Sum64())
	return strings.TrimRight(normalized[:253-len(suffix)], "-.") + suffix
}
