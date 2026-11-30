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

// Package utils holds helpers shared by the engine and the commands: Kubernetes client config,
// name generation and matching, templates and object comparison.
package utils

import (
	"bytes"
	"flag"
	"fmt"
	"regexp"
	"sync/atomic"
	"text/template"

	"k8s.io/klog/v2"
	"sigs.k8s.io/yaml"
)

// Flag2Verbosity expects flag.Lookup("v") as a parameter and returns verbosity level
func Flag2Verbosity(f *flag.Flag) int {
	if f == nil || f.Value == nil {
		return 0
	}

	obj, ok := f.Value.(*klog.Level)
	if !ok {
		return 0
	}

	return int(obj.Get().(klog.Level))
}

// ExecTemplate executes tpl with params and converts the YAML it produces to JSON.
func ExecTemplate(tpl *template.Template, params map[string]interface{}) ([]byte, error) {
	buf := new(bytes.Buffer)
	if err := tpl.Execute(buf, params); err != nil {
		return nil, fmt.Errorf("failed to execute template: %w", err)
	}

	dat, err := yaml.YAMLToJSON(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("failed to convert YAML to JSON for template: %w", err)
	}

	return dat, nil
}

var objID int64

// SetObjectID sets the counter behind the _ENUM_ value that GenerateNames hands out.
func SetObjectID(val int64) {
	atomic.StoreInt64(&objID, val)
}

// GenerateNames returns n names from the pattern template, setting _ENUM_ in params to the next
// counter value for each name. An empty pattern gives n empty names.
func GenerateNames(pattern string, n int, params map[string]interface{}) ([]string, error) {
	names := make([]string, n)
	if len(pattern) != 0 {
		tpl, err := template.New("name").Parse(pattern)
		if err != nil {
			return nil, err
		}

		for i := 0; i < n; i++ {
			params["_ENUM_"] = atomic.AddInt64(&objID, 1)
			buf := new(bytes.Buffer)
			if err := tpl.Execute(buf, params); err != nil {
				return nil, fmt.Errorf("failed to execute template %s: %w", pattern, err)
			}
			names[i] = buf.String()
		}
	}
	return names, nil
}

// Exp2Regexp compiles each expression into a regular expression.
func Exp2Regexp(expr []string) ([]*regexp.Regexp, error) {
	re := make([]*regexp.Regexp, len(expr))
	for i, r := range expr {
		var err error
		if re[i], err = regexp.Compile(r); err != nil {
			return nil, fmt.Errorf("failed to compile regexp '%s': %w", r, err)
		}
	}
	return re, nil
}
