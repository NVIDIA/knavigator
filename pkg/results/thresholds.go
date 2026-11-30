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
	"errors"
	"fmt"
	"math"
	"os"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/yaml"
)

// Threshold bounds the mean of one aggregated metric, like scheduler_perf's threshold and
// thresholdMetricSelector.
type Threshold struct {
	// Metric is the result field as -aggregate names it, such as job_wait_sec.
	Metric string `json:"metric"`
	// Stat selects one statistic of a stats object, such as p95; it becomes the stat label.
	Stat string `json:"stat,omitempty"`
	// Labels selects one row of a list, such as {class: training}.
	Labels map[string]string `json:"labels,omitempty"`
	Limit  float64           `json:"limit"`
	// ExpectLower makes Limit a maximum; otherwise it is a minimum.
	ExpectLower bool `json:"expectLower,omitempty"`
}

// key names the threshold's metric like the keys -aggregate prints.
func (t Threshold) key() string {
	labels := prometheus.Labels{}
	for k, v := range t.Labels {
		labels[k] = v
	}
	if t.Stat != "" {
		labels["stat"] = t.Stat
	}
	return metricKey(sample{name: t.Metric, labels: labels})
}

// LoadThresholds reads a YAML list of thresholds. Unknown fields are errors, so a misspelled
// expectLower cannot silently turn a maximum into a minimum.
func LoadThresholds(path string) ([]Threshold, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ts []Threshold
	if err := yaml.UnmarshalStrict(data, &ts); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, t := range ts {
		if t.Metric == "" {
			return nil, fmt.Errorf("%s: threshold %d has no metric", path, i)
		}
		if math.IsNaN(t.Limit) || math.IsInf(t.Limit, 0) {
			return nil, fmt.Errorf("%s: threshold %s has no finite limit", path, t.key())
		}
	}
	return ts, nil
}

// CheckThresholds returns one error per threshold whose metric mean is not strictly within its
// limit, as in scheduler_perf, or which no run reported, so a renamed metric cannot pass unnoticed.
func CheckThresholds(spreads map[string]Spread, ts []Threshold) error {
	var errs []error
	for _, t := range ts {
		k := t.key()
		s, ok := spreads[k]
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("%s: no run reported it", k))
		case t.ExpectLower && !(s.Mean < t.Limit):
			errs = append(errs, fmt.Errorf("%s: mean %g is not below the limit %g", k, s.Mean, t.Limit))
		case !t.ExpectLower && !(s.Mean > t.Limit):
			errs = append(errs, fmt.Errorf("%s: mean %g is not above the limit %g", k, s.Mean, t.Limit))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d thresholds failed:\n%w", len(errs), len(ts), errors.Join(errs...))
}
