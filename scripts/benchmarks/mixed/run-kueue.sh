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

# KUBECTL targets the cluster that -kubeconfig and -kubectx name, as knavigator does.
KUBECTL=(kubectl)
args=("$@")
for ((i = 0; i < ${#args[@]}; i++)); do
  case ${args[i]} in
    -kubeconfig | --kubeconfig) KUBECTL+=(--kubeconfig "${args[i + 1]-}") ;;
    -kubeconfig=* | --kubeconfig=*) KUBECTL+=(--kubeconfig "${args[i]#*=}") ;;
    -kubectx | --kubectx) KUBECTL+=(--context "${args[i + 1]-}") ;;
    -kubectx=* | --kubectx=*) KUBECTL+=(--context "${args[i]#*=}") ;;
    nodes=* | -var=nodes=* | --var=nodes=*) nodes=${args[i]##*nodes=} ;;
    gpuQuota=* | -var=gpuQuota=* | --var=gpuQuota=*) quota=${args[i]##*gpuQuota=} ;;
  esac
done
# The probes need Kueue's quota to match the fleet. With the default of 512 GPUs on the 16-node
# probes trace, Kueue would admit every job, and its jobs would queue at kube-scheduler instead.
if [ "${TRACE:-}" = mix-probes ] && ! [[ ${nodes:-} =~ ^[1-9][0-9]*$ && ${quota:-} = $((nodes * 8)) ]]; then
  echo "TRACE=mix-probes needs -var nodes and -var gpuQuota at 8 times nodes;" \
    "got nodes=${nodes:-} gpuQuota=${quota:-}" >&2
  exit 1
fi
# SubmitObj keeps an existing ClusterQueue, so a quota from an earlier -var gpuQuota would stay.
"${KUBECTL[@]}" delete clusterqueues.kueue.x-k8s.io team --ignore-not-found

# The day-long traces replay 60 times faster by default. mix-probes runs in real seconds, since the
# probes' grace periods are real seconds. A -speedup flag overrides either.
# TRACE=burst or TRACE=mix-probes replays that trace instead of run-mixed.yaml.
speedup=60
if [ "${TRACE:-}" = mix-probes ]; then
  speedup=1
fi
$REPO_HOME/bin/knavigator -speedup $speedup "$@" \
  -workflow "$REPO_HOME/resources/benchmarks/mixed/workflows/{config-nodes.yaml,config-kueue.yaml,run-${TRACE:-mixed}.yaml}"
