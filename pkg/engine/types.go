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
	"encoding/json"
	"fmt"
	"text/template"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	TaskConfigure      = "Configure"
	TaskRegisterObj    = "RegisterObj"
	TaskSubmitObj      = "SubmitObj"
	TaskSubmitTrace    = "SubmitTrace"
	TaskUpdateObj      = "UpdateObj"
	TaskCheckObj       = "CheckObj"
	TaskCheckConfigmap = "CheckConfigmap"
	TaskDeleteObj      = "DeleteObj"
	TaskCheckPod       = "CheckPod"
	TaskUpdateNodes    = "UpdateNodes"
	TaskSleep          = "Sleep"
	TaskPause          = "Pause"
	TaskEndProbe       = "EndProbe"

	OpCreate    = "create"
	OpDelete    = "delete"
	OpCmpEqual  = "equal"
	OpCmpSubset = "subset"

	DefaultCleanupTimeout = 5 * time.Minute
)

type Runnable interface {
	ID() string
	Exec(context.Context) error
}

type BaseTask struct {
	taskType string
	taskID   string
}

// ID implements Runnable interface
func (t *BaseTask) ID() string {
	return fmt.Sprintf("%s/%s", t.taskType, t.taskID)
}

type StateParams struct {
	// RefTaskID is the ID for the task from which the object was submitted
	RefTaskID string `yaml:"refTaskId"`
	// Index refers to the position of the object within the template file,
	// or it defaults to zero if the template file contains only a single object.
	Index   int                    `yaml:"index,omitempty"`
	State   map[string]interface{} `yaml:"state"`
	Timeout time.Duration          `yaml:"timeout"`
}

type TypeMeta struct {
	Kind       string `json:"kind" yaml:"kind"`
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
}

type RegisterObjParams struct {
	// Template: path to the object template; see examples in resources/templates/
	Template string `yaml:"template"`
	// NameFormat: a Go-template parameter for generating unique object names.
	// It utilizes the '_ENUM_' keyword for an incrementing counter and
	// adds the '_NAME_' key to the parameter map with the templated value.
	// Example: "job{{._ENUM_}}"
	NameFormat string `yaml:"nameFormat"`
	// PodNameFormat: an optional Go-template parameter for specifying regexp for the naming format
	// of pods spawned by the object(s). It utilizes the '_NAME_' keyword for the object name.
	// PodNameFormat should be specified when a user intends to use 'CheckPod' task.
	// Example: "{{._NAME_}}-\d+-\S+"
	PodNameFormat string `yaml:"podNameFormat,omitempty"`
	// PodCount: an optional Go-template parameter for specifying number of spawned pods per object.
	// It can contain a numerical value or refer to the template parameter.
	// PodCount should be specified when a user intends to use 'CheckPod' task.
	// Example: "2" or "{{.replicas}}"
	PodCount string `yaml:"podCount,omitempty"`

	// derived
	gvr         []schema.GroupVersionResource
	objTpl      []*template.Template
	podNameTpl  *template.Template
	podCountTpl *template.Template
}

// ObjInfo contains object GVR and an optional list of derived pod names
type ObjInfo struct {
	Names     []string
	Namespace string
	GVR       []schema.GroupVersionResource
	PodCount  int
	PodRegexp []string
	Submitted time.Time
	// Class is the "class" parameter the object was submitted with, such as a SubmitTrace class
	Class string
	// Trace is the "traceDigest" parameter the object was submitted with, as SubmitTrace sets it
	Trace string
	// Account is the "account" parameter the object was submitted with, such as a SubmitTrace account
	Account string
	// FairShareWeight is the "fairShareWeight" parameter the object was submitted with; 0 when unset
	FairShareWeight float64
	// Existing[j][i] is true when the object named Names[j] with GVR[i] was already
	// present, so SubmitObj with canExist did not create it. Cleanup skips those
	// objects. A nil slice at either level means every object was created.
	Existing [][]bool
}

// PreExisting reports whether the object named Names[j] with GVR[i] was already
// present before the task that recorded this info ran.
func (info *ObjInfo) PreExisting(j, i int) bool {
	return j < len(info.Existing) && i < len(info.Existing[j]) && info.Existing[j][i]
}

// NewObjInfo creates new ObjInfo
func NewObjInfo(names []string, ns string, gvr []schema.GroupVersionResource, podCount int, podRegexp ...string) *ObjInfo {
	return &ObjInfo{
		Names:     names,
		Namespace: ns,
		GVR:       gvr,
		PodCount:  podCount,
		PodRegexp: podRegexp,
	}
}

// ObjInfoAccessor defines interface for getting and setting object info
type ObjInfoAccessor interface {
	// SetObjType maps object type to RegisterObjParams
	SetObjType(string, *RegisterObjParams) error
	// GetObjType returns RegisterObjParams for given object type, where object type is formatted as "<resource>.<group>"
	GetObjType(string) (*RegisterObjParams, error)
	// SetObjInfo maps task ID to ObjInfo
	SetObjInfo(string, *ObjInfo) error
	// GetObjInfo returns ObjInfo for given task ID
	GetObjInfo(string) (*ObjInfo, error)
}

// CleanupInfo contains instructions on whether and how to clean up data after the test
type CleanupInfo struct {
	Enabled bool
	Timeout time.Duration
}

// Probe is a capability probe that a workflow ended with EndProbe. -results writes the probes of the
// run to probes.json.
type Probe struct {
	// Capability is the name of the probe, the value of the probe label on its Jobs and pods.
	Capability string
	// Params are the probe's parameters as JSON, for the verdict code to decode.
	Params json.RawMessage
	// WindowEnd is the end of the probe's evidence window, in UTC on the host's clock.
	WindowEnd time.Time
}

// ProbeAdder records the probes that the workflows end.
type ProbeAdder interface {
	// AddProbe records a probe. It fails when a probe with the same capability ended before.
	AddProbe(Probe) error
}
