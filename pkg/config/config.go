/*
 * SPDX-FileCopyrightText: Copyright (c) 2024 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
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

// Package config parses workflow files into tasks and holds the Kubernetes client settings.
package config

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// KubeConfig selects the kubeconfig file and context and sets the client's API rate limits.
type KubeConfig struct {
	KubeConfigPath string
	KubeCtx        string
	QPS            float64
	Burst          int
}

// Workflow is a named list of tasks that the engine runs in order.
type Workflow struct {
	Name        string  `yaml:"name"`
	Description string  `yaml:"description,omitempty"`
	Tasks       []*Task `yaml:"tasks"`
	// Path is the file the workflow was read from, cleaned, and Digest is "sha256:<hex>" of its text
	// after -var substitution, so a run's results can name the workflow that ran. Both are empty for a
	// workflow parsed by New. Neither is YAML: klient posts a Workflow to the server as YAML.
	Path   string `yaml:"-"`
	Digest string `yaml:"-"`
}

// Task is one workflow step: an ID that later tasks can refer to, a type that selects the engine
// task, and the parameters for that type.
type Task struct {
	ID          string                 `yaml:"id"`
	Type        string                 `yaml:"type"`
	Description string                 `yaml:"description,omitempty"`
	Params      map[string]interface{} `yaml:"params,omitempty"`
}

// New populates workflow config from raw data
func New(data []byte) (*Workflow, error) {
	var config Workflow

	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, err
	}

	if err := config.validate(); err != nil {
		return nil, err
	}

	return &config, nil
}

// Vars holds -var values for ${name} and ${name:-default} references in workflow files.
// $${name} stays a literal ${name}, and a default cannot contain '}'.
type Vars map[string]string

var (
	varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	varRef  = regexp.MustCompile(`\$?\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)
)

// TopologyVarPrefix starts the vars that -topology sets from its model. Workflows may ignore them.
const TopologyVarPrefix = "topology_"

// Set implements flag.Value, so -var name=value can repeat.
func (v Vars) Set(s string) error {
	name, value, ok := strings.Cut(s, "=")
	if !ok || !varName.MatchString(name) {
		return fmt.Errorf("want name=value, got %q", s)
	}
	if strings.HasPrefix(name, TopologyVarPrefix) {
		return fmt.Errorf("%s vars come from -topology, got %q", TopologyVarPrefix, name)
	}
	v[name] = value
	return nil
}

func (v Vars) String() string {
	pairs := make([]string, 0, len(v))
	for name, value := range v {
		pairs = append(pairs, name+"="+value)
	}
	slices.Sort(pairs)
	return strings.Join(pairs, ",")
}

// expand replaces ${name} and ${name:-default} in data before YAML parsing, so values keep
// their YAML types. Inner references expand first, so ${size_${level}} picks a var by another
// var's value. It records each var it uses in used.
func (v Vars) expand(data []byte, used map[string]bool) ([]byte, error) {
	// Every $ that must stay as written, from an escaped $${name}, a value or a default, becomes
	// this marker, so a later pass expands only references written in the workflow.
	const dollar = "\x00"
	literal := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("$"), []byte(dollar)) }
	for pass := 0; ; pass++ {
		var missing []string
		matched := false
		data = varRef.ReplaceAllFunc(data, func(ref []byte) []byte {
			matched = true
			if ref[1] == '$' {
				return literal(ref[1:])
			}
			m := varRef.FindSubmatch(ref)
			name := string(m[1])
			if value, ok := v[name]; ok {
				used[name] = true
				return literal([]byte(value))
			}
			if m[2] != nil {
				return literal(m[2])
			}
			missing = append(missing, name)
			return ref
		})
		if len(missing) != 0 {
			slices.Sort(missing)
			missing = slices.Compact(missing)
			return nil, fmt.Errorf("no value for %s; pass -var name=value", strings.Join(missing, ", "))
		}
		if !matched {
			return bytes.ReplaceAll(data, []byte(dollar), []byte("$")), nil
		}
		if pass == 8 {
			return nil, fmt.Errorf("vars still refer to vars after %d passes", pass+1)
		}
	}
}

// unused returns an error naming vars that no workflow referenced, which catches typos.
func (v Vars) unused(used map[string]bool) error {
	var names []string
	for name := range v {
		if !used[name] && !strings.HasPrefix(name, TopologyVarPrefix) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return fmt.Errorf("no workflow uses -var %s", strings.Join(names, ", "))
}

// NewFromFile populates workflow config from YAML file, after expanding vars
func NewFromFile(path string, vars Vars) (*Workflow, error) {
	used := map[string]bool{}
	cfg, err := newFromFile(path, vars, used)
	if err != nil {
		return nil, err
	}
	return cfg, vars.unused(used)
}

func newFromFile(path string, vars Vars, used map[string]bool) (*Workflow, error) {
	path = filepath.Clean(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if data, err = vars.expand(data, used); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	cfg, err := New(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg.Path, cfg.Digest = path, Digest(data)
	return cfg, nil
}

// Digest is "sha256:<hex>" of data, in the form of an OCI image digest.
func Digest(data []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

// NewFromPaths populates workflow configs from files and dirs, after expanding vars
func NewFromPaths(paths string, vars Vars) ([]*Workflow, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("empty filepaths")
	}

	files, err := parsePaths(paths)
	if err != nil {
		return nil, err
	}

	configs := []*Workflow{}
	used := map[string]bool{}
	var cfg *Workflow
	for _, path := range files {
		fileInfo, err := os.Stat(path)
		if err != nil {
			return nil, err
		}

		if fileInfo.IsDir() {
			files, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			for _, file := range files {
				if !file.IsDir() {
					if cfg, err = newFromFile(filepath.Join(path, file.Name()), vars, used); err != nil {
						return nil, err
					}
					configs = append(configs, cfg)
				}
			}
		} else {
			if cfg, err = newFromFile(path, vars, used); err != nil {
				return nil, err
			}
			configs = append(configs, cfg)
		}
	}

	return configs, vars.unused(used)
}

// validate performs checks of mandatory fields
func (c *Workflow) validate() error {
	if len(c.Tasks) == 0 {
		return fmt.Errorf("test %s has no tasks", c.Name)
	}
	for i, task := range c.Tasks {
		if task == nil {
			return fmt.Errorf("empty task for tasks[%d]", i)
		}
		if len(task.ID) == 0 {
			return fmt.Errorf("missing task ID for tasks[%d]", i)
		}
		if len(task.Type) == 0 {
			return fmt.Errorf("missing task type for tasks[%d]", i)
		}
	}
	return nil
}

func parsePaths(paths string) ([]string, error) {
	start, n := 0, len(paths)
	braces := false
	ret := []string{}

	for i := 0; i < n; i++ {
		switch paths[i] {
		case '{':
			if braces {
				return nil, fmt.Errorf("unbalanced braces in %q", paths)
			}
			braces = true
		case '}':
			if !braces {
				return nil, fmt.Errorf("unbalanced braces in %q", paths)
			}
			braces = false
		case ',':
			if !braces {
				ret = append(ret, expandBraces(strings.TrimSpace(paths[start:i]))...)
				start = i + 1
			}
		}
	}
	if braces {
		return nil, fmt.Errorf("unbalanced braces in %q", paths)
	}
	if start < n {
		ret = append(ret, expandBraces(strings.TrimSpace(paths[start:n]))...)
	}

	return ret, nil
}

func expandBraces(pattern string) []string {
	start := strings.Index(pattern, "{")
	if start == -1 {
		return []string{pattern}
	}
	end := strings.Index(pattern[start:], "}")
	if end == -1 {
		return []string{pattern}
	}
	end += start
	prefix := pattern[:start]
	suffix := pattern[end+1:]
	parts := strings.Split(pattern[start+1:end], ",")

	var res []string
	for _, part := range parts {
		res = append(res, expandBraces(prefix+part+suffix)...)
	}
	return res
}
