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

package engine

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"text/template"

	"go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/restmapper"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
)

var reDelim *regexp.Regexp

// RegisterObjTask registers an object template and its naming rules, so that later tasks can
// submit, update, check and delete objects of that kind by referring to this task's ID.
type RegisterObjTask struct {
	BaseTask
	RegisterObjParams

	client   discovery.DiscoveryInterface
	accessor ObjInfoAccessor

	gvk []schema.GroupVersionKind
}

func init() {
	reDelim = regexp.MustCompile(`(?m)^---[ \t]*\r?$`)
}

// newRegisterObjTask initializes and returns RegisterObjTask
func newRegisterObjTask(client *discovery.DiscoveryClient, accessor ObjInfoAccessor, cfg *config.Task) (*RegisterObjTask, error) {
	if client == nil {
		return nil, fmt.Errorf("%s/%s: DiscoveryClient is not set", cfg.Type, cfg.ID)
	}

	task := &RegisterObjTask{
		BaseTask: BaseTask{
			taskType: cfg.Type,
			taskID:   cfg.ID,
		},
		client:   client,
		accessor: accessor,
	}

	if err := task.validate(cfg.Params); err != nil {
		return nil, err
	}

	return task, nil
}

// validate initializes and validates parameters for RegisterObjTask.
func (task *RegisterObjTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.RegisterObjParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}

	if len(task.Template) == 0 {
		return fmt.Errorf("%s: must specify template", task.ID())
	}

	tplData, err := os.ReadFile(task.Template)
	if err != nil {
		return fmt.Errorf("%s: failed to read %s: %w", task.ID(), task.Template, err)
	}

	tplStr := string(tplData)
	task.gvk = []schema.GroupVersionKind{}
	task.objTpl = []*template.Template{}

	blocks := reDelim.Split(tplStr, -1)
	for _, block := range blocks {
		if isBlank(block) {
			continue // a leading or trailing separator leaves an empty document
		}
		var ver, kind string
		scanner := bufio.NewScanner(strings.NewReader(block))
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "apiVersion:") {
				ver = yamlScalar(line[11:])
			}
			if strings.HasPrefix(line, "kind:") {
				kind = yamlScalar(line[5:])
			}
			if len(ver) != 0 && len(kind) != 0 {
				break
			}
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("%s: failed to process template %s: %w", task.ID(), task.Template, err)
		}
		if len(ver) == 0 {
			return fmt.Errorf("%s: failed to fetch 'apiVersion' from template %s", task.ID(), task.Template)
		}
		if len(kind) == 0 {
			return fmt.Errorf("%s: failed to fetch 'kind' from template %s", task.ID(), task.Template)
		}

		gvk := schema.FromAPIVersionAndKind(ver, kind)
		log.InfoS("Registering object type", "gvk", gvk)
		task.gvk = append(task.gvk, gvk)

		objTpl, err := template.New(gvk.String()).Parse(block)
		if err != nil {
			return fmt.Errorf("%s: failed to parse template %s: %w", task.ID(), task.Template, err)
		}
		task.objTpl = append(task.objTpl, objTpl)
	}

	if len(task.gvk) == 0 {
		return fmt.Errorf("%s: template %s has no objects", task.ID(), task.Template)
	}

	if len(task.PodNameFormat) != 0 {
		if task.podNameTpl, err = template.New("podname").Parse(task.PodNameFormat); err != nil {
			return fmt.Errorf("%s: failed to parse podname template: %w", task.ID(), err)
		}
	}

	if len(task.PodCount) != 0 {
		if task.podNameTpl == nil {
			return fmt.Errorf("%s: must define podNameFormat with podCount", task.ID())
		}
		if task.podCountTpl, err = template.New("podcount").Parse(task.PodCount); err != nil {
			return fmt.Errorf("%s: failed to parse podcount template: %w", task.ID(), err)
		}
	} else if task.podNameTpl != nil {
		return fmt.Errorf("%s: must define podCount with podNameFormat", task.ID())
	}

	return nil
}

// Exec implements Runnable interface
func (task *RegisterObjTask) Exec(_ context.Context) error {
	groupResources, err := restmapper.GetAPIGroupResources(task.client)
	if err != nil {
		return fmt.Errorf("%s: failed to retrieve API resources: %w", task.ID(), err)
	}
	mapper := restmapper.NewDiscoveryRESTMapper(groupResources)

	task.gvr = make([]schema.GroupVersionResource, 0, len(task.gvk))
	for _, gvk := range task.gvk {
		// Map the template's exact group and version, including built-in kinds.
		mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return fmt.Errorf("%s: failed to find resource for %s: %w", task.ID(), gvk.String(), err)
		}
		task.gvr = append(task.gvr, mapping.Resource)
	}
	return task.accessor.SetObjType(task.taskID, &task.RegisterObjParams)
}

// isBlank reports whether the block has only empty lines and comments.
func isBlank(block string) bool {
	for _, line := range strings.Split(block, "\n") {
		if line = strings.TrimSpace(line); len(line) != 0 && !strings.HasPrefix(line, "#") {
			return false
		}
	}
	return true
}

// yamlScalar returns the value of a one-line YAML scalar without its quotes or trailing comment.
func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) != 0 && (s[0] == '"' || s[0] == '\'') {
		if end := strings.IndexByte(s[1:], s[0]); end >= 0 {
			return s[1 : 1+end]
		}
	}
	if i := strings.Index(s, " #"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
