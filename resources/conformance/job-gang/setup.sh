#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# KWOK's fast stages complete job pods as soon as they run, so a scheduler that starts the gang
# pod by pod would fail at all-running instead of none-running. This stage keeps them running.
set -e
REPO_HOME=$(readlink -f "$(dirname "$(readlink -f "$0")")/../../..")
kubectl apply -f "$REPO_HOME/charts/overrides/kwok/pod-complete.yaml"
# KWOK has no signal for a loaded stage; without a pause the first pods can still use the old one.
sleep 5
