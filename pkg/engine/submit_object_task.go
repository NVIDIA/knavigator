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
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/maja42/goval"
	"go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/utils"
)

type SubmitObjTask struct {
	BaseTask
	submitObjTaskParams
	client   *dynamic.DynamicClient
	accessor ObjInfoAccessor
}

type submitObjTaskParams struct {
	// RefTaskID: task ID of the corresponding RegisterObjTask
	RefTaskID string `yaml:"refTaskId"`
	// Count: number of objects to submit; default 1.
	Count int `yaml:"count"`
	// CanExist: true is an object can exist
	CanExist bool `yaml:"canExist"`
	// Params: a map of key:value pairs to be used when executing object and name templates.
	Params map[string]interface{} `yaml:"params"`
}

type objectMeta struct {
	Name        string             `json:"name" yaml:"name"`
	Namespace   string             `json:"namespace,omitempty" yaml:"namespace,omitempty"`
	Labels      map[string]*string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Annotations map[string]*string `json:"annotations,omitempty" yaml:"annotations,omitempty"`
}

type GenericObject struct {
	TypeMeta `json:",inline" yaml:",inline"`
	Metadata objectMeta  `json:"metadata" yaml:"metadata"`
	Spec     interface{} `json:"spec" yaml:"spec"`
	// Fields holds the other top-level fields of the object, such as the data of a ConfigMap.
	Fields map[string]interface{} `json:"-" yaml:"-"`
}

// newSubmitObjTask initializes and returns SubmitObjTask
func newSubmitObjTask(client *dynamic.DynamicClient, accessor ObjInfoAccessor, cfg *config.Task) (*SubmitObjTask, error) {
	if client == nil {
		return nil, fmt.Errorf("%s/%s: DynamicClient is not set", cfg.Type, cfg.ID)
	}

	task := &SubmitObjTask{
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

// validate initializes and validates parameters for SubmitObjTask.
func (task *SubmitObjTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %v", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.submitObjTaskParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %v", task.ID(), err)
	}

	if len(task.RefTaskID) == 0 {
		return fmt.Errorf("%s: must specify refTaskId", task.ID())
	}

	if task.Count == 0 {
		task.Count = 1 // default
	} else if task.Count < 0 {
		return fmt.Errorf("%s: 'count' must be a positive number", task.ID())
	}

	// Exec adds _ENUM_ and _NAME_ to Params, so it must be a map even when the task sets no params.
	if task.Params == nil {
		task.Params = make(map[string]interface{})
	}
	if _, err := fairShareWeight(task.Params); err != nil {
		return fmt.Errorf("%s: %v", task.ID(), err)
	}

	return nil
}

// validWeight reports whether w is a fair-share weight results can use. Weights are relative, and
// the bounds keep any sum of them finite and the ratio of any two at most 1e12.
func validWeight(w float64) bool { return w >= 1e-6 && w <= 1e6 }

// fairShareWeight reads the optional fairShareWeight parameter, 0 when unset. SubmitTrace sets a
// float, and YAML gives a whole number as an int.
func fairShareWeight(params map[string]interface{}) (float64, error) {
	var w float64
	switch v := params["fairShareWeight"].(type) {
	case nil:
		return 0, nil
	case float64:
		w = v
	case int:
		w = float64(v)
	}
	if !validWeight(w) {
		return 0, fmt.Errorf("'fairShareWeight' is %#v; it must be a number from 0.000001 to 1000000", params["fairShareWeight"])
	}
	return w, nil
}

// Exec implements Runnable interface
func (task *SubmitObjTask) Exec(ctx context.Context) error {
	regObjParams, err := task.accessor.GetObjType(task.RefTaskID)
	if err != nil {
		return fmt.Errorf("%s: failed to get object type: %v", task.ID(), err)
	}

	if task.Count > 1 && len(regObjParams.NameFormat) == 0 {
		return fmt.Errorf("%s: multi-instance objects must specify 'nameFormat' during object registration", task.ID())
	}

	objs, names, podCount, podRegexp, err := task.getGenericObjects(regObjParams)
	if err != nil {
		return err
	}
	// Without nameFormat the template names the object. Cleanup deletes that one name under each kind
	// of the template, so every document needs it.
	for n := range names {
		if len(names[n]) != 0 {
			continue
		}
		names[n] = objs[n][0].Metadata.Name
		for _, obj := range objs[n][1:] {
			if obj.Metadata.Name != names[n] {
				return fmt.Errorf("%s: without 'nameFormat' the documents of a template need the same name, but %s %q differs from %q",
					task.ID(), obj.Kind, obj.Metadata.Name, names[n])
			}
		}
	}

	existing := map[schema.GroupVersionResource][]string{}
	submitted := time.Now()
	for n, arr := range objs {
		for i, obj := range arr {
			crd := &unstructured.Unstructured{Object: map[string]interface{}{}}
			for k, v := range obj.Fields {
				crd.Object[k] = v
			}
			crd.Object["apiVersion"] = obj.APIVersion
			crd.Object["kind"] = obj.Kind
			crd.Object["metadata"] = obj.Metadata
			if obj.Spec != nil {
				crd.Object["spec"] = obj.Spec
			}

			if task.CanExist {
				if task.exists(ctx, regObjParams.gvr[i], &obj.Metadata) {
					log.V(4).Infof("Object %s/%s already exist", obj.Kind, obj.Metadata.Name)
					existing[regObjParams.gvr[i]] = append(existing[regObjParams.gvr[i]], names[n])
					continue
				}
			}

			if _, err := task.client.Resource(regObjParams.gvr[i]).Namespace(obj.Metadata.Namespace).Create(ctx, crd, metav1.CreateOptions{}); err != nil {
				// A name that the template sets may be taken by an object of another owner. One from
				// nameFormat is taken by an earlier run, and cleanup deletes that leftover.
				if len(regObjParams.NameFormat) == 0 && errors.IsAlreadyExists(err) {
					existing[regObjParams.gvr[i]] = append(existing[regObjParams.gvr[i]], names[n])
				}
				// The objects created so far, and this one, which may have created some of its
				// documents, still belong to the run, so cleanup has to know them.
				if len(podRegexp) > 0 {
					podRegexp = podRegexp[:n+1]
				}
				partial := NewObjInfo(names[:n+1], objs[0][0].Metadata.Namespace, regObjParams.gvr, podCount, podRegexp...)
				partial.Existing = existing
				if setErr := task.accessor.SetObjInfo(task.taskID, partial); setErr != nil {
					log.Warningf("%s: cannot track the objects created before the failure: %v", task.ID(), setErr)
				}
				return fmt.Errorf("%s: failed to create resource %s %s: %v",
					task.ID(), regObjParams.gvr[i].String(), crd.GetName(), err)
			}
		}
	}

	info := NewObjInfo(names, objs[0][0].Metadata.Namespace, regObjParams.gvr, podCount, podRegexp...)
	info.Existing = existing
	info.Submitted = submitted
	info.Class, _ = task.Params["class"].(string)
	info.Trace, _ = task.Params["traceDigest"].(string)
	// YAML gives a numeric account, such as a project code, as a number.
	if a := task.Params["account"]; a != nil {
		info.Account = fmt.Sprint(a)
	}
	info.FairShareWeight, _ = fairShareWeight(task.Params)
	return task.accessor.SetObjInfo(task.taskID, info)
}

// exists reports whether the object is in the cluster. One that is being deleted, such as a queue
// that the cleanup of the last run deleted, is about to go, so exists waits for that. When the wait
// is too long, Create reports the object that is still there.
func (task *SubmitObjTask) exists(ctx context.Context, gvr schema.GroupVersionResource, meta *objectMeta) bool {
	var found bool
	_ = wait.PollUntilContextTimeout(ctx, 200*time.Millisecond, time.Minute, true, func(ctx context.Context) (bool, error) {
		obj, err := task.client.Resource(gvr).Namespace(meta.Namespace).Get(ctx, meta.Name, metav1.GetOptions{})
		found = err == nil && obj.GetDeletionTimestamp() == nil
		return found || err != nil, nil
	})
	return found
}

func (task *SubmitObjTask) getGenericObjects(regObjParams *RegisterObjParams) ([][]*GenericObject, []string, int, []string, error) {
	names, err := utils.GenerateNames(regObjParams.NameFormat, task.Count, task.Params)
	if err != nil {
		return nil, nil, 0, nil, fmt.Errorf("%s: failed to generate object names: %v", task.ID(), err)
	}

	objs := make([][]*GenericObject, task.Count)
	podRegexp := []string{}

	for i := 0; i < task.Count; i++ {
		if len(names[i]) != 0 {
			task.Params["_NAME_"] = names[i]
		}
		objs[i] = make([]*GenericObject, len(regObjParams.objTpl))
		for j, objTpl := range regObjParams.objTpl {
			data, err := utils.ExecTemplate(objTpl, task.Params)
			if err != nil {
				return nil, nil, 0, nil, err
			}
			if err = yaml.Unmarshal(data, &objs[i][j]); err != nil {
				return nil, nil, 0, nil, err
			}
			// A document wrapped in an if that is false renders nothing.
			if objs[i][j] == nil {
				return nil, nil, 0, nil, fmt.Errorf("%s: document %d of the template renders no object", task.ID(), j+1)
			}
		}
		// Without nameFormat the template names the object.
		if len(names[i]) == 0 && len(objs[i]) != 0 {
			task.Params["_NAME_"] = objs[i][0].Metadata.Name
		}

		if regObjParams.podNameTpl != nil {
			// The pod name format is a regexp, not YAML: ExecTemplate's conversion to JSON
			// would double each backslash, so "\d" would no longer match a digit.
			var re strings.Builder
			if err = regObjParams.podNameTpl.Execute(&re, task.Params); err != nil {
				return nil, nil, 0, nil, fmt.Errorf("failed to execute template: %w", err)
			}
			podRegexp = append(podRegexp, strings.TrimSpace(re.String()))
		}
	}

	var podCount int
	if regObjParams.podCountTpl != nil {
		data, err := utils.ExecTemplate(regObjParams.podCountTpl, task.Params)
		if err != nil {
			return nil, nil, 0, nil, err
		}
		str := strings.TrimSuffix(strings.TrimPrefix(string(data), "\""), "\"")
		eval := goval.NewEvaluator()
		result, err := eval.Evaluate(str, nil, nil)
		if err != nil {
			return nil, nil, 0, nil, fmt.Errorf("%s: failed to evaluate pod count %s %v", task.ID(), str, err)
		}

		var ok bool
		if podCount, ok = result.(int); !ok {
			return nil, nil, 0, nil, fmt.Errorf("%s: failed to convert pod count %s to int", task.ID(), str)
		}

		podCount *= task.Count
	}
	log.V(4).Infof("Generating object specs; podCount:%d podRegexp:%v", podCount, podRegexp)

	return objs, names, podCount, podRegexp, nil
}

func (obj *GenericObject) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var o struct {
		TypeMeta `yaml:",inline"`
		Metadata objectMeta             `yaml:"metadata"`
		Spec     map[string]interface{} `yaml:"spec"`
	}

	err := unmarshal(&o)
	if err != nil {
		return err
	}

	var all map[string]interface{}
	if err = unmarshal(&all); err != nil {
		return err
	}

	obj.TypeMeta = o.TypeMeta
	obj.Metadata = o.Metadata
	if o.Spec != nil {
		obj.Spec = convertMap(o.Spec)
	}
	for k, v := range all {
		switch k {
		case "apiVersion", "kind", "metadata", "spec":
		default:
			if obj.Fields == nil {
				obj.Fields = map[string]interface{}{}
			}
			obj.Fields[k] = convertMap(v)
		}
	}
	return nil
}

func convertMap(obj interface{}) interface{} {
	switch v := obj.(type) {
	case map[interface{}]interface{}:
		converted := make(map[string]interface{})
		for key, val := range v {
			converted[fmt.Sprintf("%v", key)] = convertMap(val)
		}
		return converted
	case []interface{}:
		for i, val := range v {
			v[i] = convertMap(val)
		}
	case map[string]interface{}:
		for key, val := range v {
			v[key] = convertMap(val)
		}
	}
	return obj
}
