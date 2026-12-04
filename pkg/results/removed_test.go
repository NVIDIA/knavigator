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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRemoved(t *testing.T) {
	now := metav1.Now()
	withCondition := func(c corev1.PodCondition) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{c}}}
	}

	testCases := []struct {
		name string
		pod  *corev1.Pod
		want bool
	}{
		{name: "plain pod", pod: &corev1.Pod{}, want: false},
		{name: "being deleted", pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &now}}, want: true},
		{
			name: "disrupted",
			pod:  withCondition(corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue}),
			want: true,
		},
		{
			name: "disruption condition is false",
			pod:  withCondition(corev1.PodCondition{Type: corev1.DisruptionTarget, Status: corev1.ConditionFalse}),
			want: false,
		},
		{
			name: "another condition is true",
			pod:  withCondition(corev1.PodCondition{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}),
			want: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, removed(tc.pod))
		})
	}
}
