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

set -e

# shellcheck source=../common.sh
source "$(dirname "$(readlink -f "$0")")/../common.sh"
parse_args "$@"
set -- "${KNAV_ARGS[@]}"

# The day-long traces replay 60 times faster by default. mix-probes runs in real seconds, since the
# probes' grace periods are real seconds. A -speedup flag overrides either.
# TRACE=burst or TRACE=mix-probes replays that trace instead of run-mixed.yaml.
speedup=60
if [ "${TRACE:-}" = mix-probes ]; then
  speedup=1
fi
$REPO_HOME/bin/knavigator -speedup $speedup "$@" \
  -workflow "$REPO_HOME/resources/benchmarks/mixed/workflows/{config-nodes.yaml,config-volcano.yaml,run-${TRACE:-mixed}.yaml}"
