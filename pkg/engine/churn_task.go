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
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
)

const (
	ChurnCreate   = "create"
	ChurnRecreate = "recreate"
)

// ChurnTask creates objects from a registered template in the background, one per interval,
// until the workflow ends. It mirrors the churn op of the Kubernetes scheduler_perf suite.
type ChurnTask struct {
	BaseTask
	churnTaskParams
	client   *dynamic.DynamicClient
	accessor ObjInfoAccessor
	// startBackground runs the loop until the engine resets.
	startBackground func(context.Context, func(context.Context))
}

type churnTaskParams struct {
	// RefTaskID: task ID of the RegisterObjTask used as the object template
	RefTaskID string `yaml:"refTaskId"`
	// Mode: "create" keeps creating objects; "recreate" creates Count objects, then deletes them, and repeats
	Mode string `yaml:"mode"`
	// Interval: time between two churn steps; default 500ms
	Interval time.Duration `yaml:"interval"`
	// Count: number of objects to create in "create" mode (0 is unlimited), or to cycle in "recreate" mode
	Count int `yaml:"count"`
	// Params: a map of key:value pairs to be used when executing object and name templates
	Params map[string]interface{} `yaml:"params"`
}

type churnObject struct {
	gvr       schema.GroupVersionResource
	namespace string
	name      string
}

func newChurnTask(client *dynamic.DynamicClient, accessor ObjInfoAccessor,
	start func(context.Context, func(context.Context)), cfg *config.Task) (*ChurnTask, error) {
	if client == nil {
		return nil, fmt.Errorf("%s/%s: DynamicClient is not set", cfg.Type, cfg.ID)
	}

	task := &ChurnTask{
		BaseTask: BaseTask{
			taskType: cfg.Type,
			taskID:   cfg.ID,
		},
		client:          client,
		accessor:        accessor,
		startBackground: start,
	}

	if err := task.validate(cfg.Params); err != nil {
		return nil, err
	}

	return task, nil
}

func (task *ChurnTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %v", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.churnTaskParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %v", task.ID(), err)
	}

	if len(task.RefTaskID) == 0 {
		return fmt.Errorf("%s: must specify refTaskId", task.ID())
	}
	if task.Mode != ChurnCreate && task.Mode != ChurnRecreate {
		return fmt.Errorf("%s: 'mode' must be %q or %q", task.ID(), ChurnCreate, ChurnRecreate)
	}
	if task.Count < 0 {
		return fmt.Errorf("%s: 'count' cannot be negative", task.ID())
	}
	if task.Mode == ChurnRecreate && task.Count == 0 {
		return fmt.Errorf("%s: 'count' must be positive in %q mode", task.ID(), ChurnRecreate)
	}
	if task.Interval < 0 {
		return fmt.Errorf("%s: 'interval' cannot be negative", task.ID())
	}
	if task.Interval == 0 {
		task.Interval = 500 * time.Millisecond
	}
	if task.Params == nil {
		task.Params = make(map[string]interface{})
	}

	return nil
}

// Exec implements Runnable interface. It starts the churn loop and returns at once.
func (task *ChurnTask) Exec(ctx context.Context) error {
	regObjParams, err := task.accessor.GetObjType(task.RefTaskID)
	if err != nil {
		return fmt.Errorf("%s: failed to get object type: %v", task.ID(), err)
	}
	if len(regObjParams.NameFormat) == 0 {
		return fmt.Errorf("%s: churn objects must specify 'nameFormat' during object registration", task.ID())
	}

	log.Infof("%s: churning %s objects every %s", task.ID(), task.Mode, task.Interval)
	task.startBackground(ctx, func(ctx context.Context) { task.run(ctx, regObjParams) })
	return nil
}

func (task *ChurnTask) run(ctx context.Context, regObjParams *RegisterObjParams) {
	// The renderer keeps the params map to itself, as the loop is its only user.
	render := &SubmitObjTask{
		BaseTask:            task.BaseTask,
		submitObjTaskParams: submitObjTaskParams{RefTaskID: task.RefTaskID, Count: 1, Params: task.Params},
	}

	// In recreate mode each slot alternates between creating an object and deleting it.
	var live [][]churnObject
	if task.Mode == ChurnRecreate {
		live = make([][]churnObject, task.Count)
	}
	created := 0

	// Delete what is left on a fresh context, since ctx is already done here.
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DefaultCleanupTimeout)
		defer cancel()
		n := 0
		for _, objs := range live {
			task.deleteObjects(cctx, objs)
			n += len(objs)
		}
		log.Infof("%s: stopped after creating %d objects; deleted %d left over", task.ID(), created, n)
	}()

	ticker := time.NewTicker(task.Interval)
	defer ticker.Stop()
	for step := 0; ; step++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if task.Mode == ChurnCreate {
			if task.Count != 0 && created >= task.Count {
				continue
			}
			if objs := task.createObjects(ctx, render, regObjParams); objs != nil {
				live = append(live, objs)
				created++
			}
			continue
		}

		slot := step % task.Count
		if live[slot] == nil {
			if live[slot] = task.createObjects(ctx, render, regObjParams); live[slot] != nil {
				created++
			}
		} else {
			task.deleteObjects(ctx, live[slot])
			live[slot] = nil
		}
	}
}

// createObjects creates one instance of the template. Errors are logged, not returned, since a
// background loop has no caller to return them to.
func (task *ChurnTask) createObjects(ctx context.Context, render *SubmitObjTask, regObjParams *RegisterObjParams) []churnObject {
	objs, _, _, _, err := render.getGenericObjects(regObjParams)
	if err != nil {
		log.Errorf("%s: failed to render object: %v", task.ID(), err)
		return nil
	}

	var done []churnObject
	for i, obj := range objs[0] {
		crd := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": obj.APIVersion,
				"kind":       obj.Kind,
				"metadata":   obj.Metadata,
				"spec":       obj.Spec,
			},
		}
		gvr := regObjParams.gvr[i]
		if _, err := task.client.Resource(gvr).Namespace(obj.Metadata.Namespace).Create(ctx, crd, metav1.CreateOptions{}); err != nil {
			if ctx.Err() == nil {
				log.Errorf("%s: failed to create %s %s: %v", task.ID(), gvr.String(), obj.Metadata.Name, err)
			}
			continue
		}
		done = append(done, churnObject{gvr: gvr, namespace: obj.Metadata.Namespace, name: obj.Metadata.Name})
	}
	return done
}

func (task *ChurnTask) deleteObjects(ctx context.Context, objs []churnObject) {
	prop := metav1.DeletePropagationBackground
	opt := metav1.DeleteOptions{PropagationPolicy: &prop}
	for _, obj := range objs {
		if err := task.client.Resource(obj.gvr).Namespace(obj.namespace).Delete(ctx, obj.name, opt); err != nil {
			log.Errorf("%s: failed to delete %s %s: %v", task.ID(), obj.gvr.String(), obj.name, err)
		}
	}
}
