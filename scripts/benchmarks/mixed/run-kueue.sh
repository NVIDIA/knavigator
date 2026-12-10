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

REPO_HOME=$(readlink -f $(dirname $(readlink -f "$0"))/../../../)

# KUBECTL targets the cluster that -kubeconfig and -kubectx name, as knavigator does.
KUBECTL=(kubectl)
args=("$@")
unset nodes quota # only the -var flags set these
for ((i = 0; i < ${#args[@]}; i++)); do
  var=
  case ${args[i]} in
    -kubeconfig | --kubeconfig) KUBECTL+=(--kubeconfig "${args[i + 1]-}") ;;
    -kubeconfig=* | --kubeconfig=*) KUBECTL+=(--kubeconfig "${args[i]#*=}") ;;
    -kubectx | --kubectx) KUBECTL+=(--context "${args[i + 1]-}") ;;
    -kubectx=* | --kubectx=*) KUBECTL+=(--context "${args[i]#*=}") ;;
    -var | --var) var=${args[i + 1]-} ;;
    -var=* | --var=*) var=${args[i]#*=} ;;
  esac
  case $var in
    nodes=*) nodes=${var#nodes=} ;;
    gpuQuota=*) quota=${var#gpuQuota=} ;;
  esac
done
# fleet_quota NODES QUOTA holds when NODES is a whole number from 1 to 999999 with no leading zero
# (bash arithmetic would read 08 as octal, and wrap for larger values) and QUOTA is 8 times NODES.
fleet_quota() {
  [[ $1 =~ ^[1-9][0-9]{0,5}$ && $2 = $(($1 * 8)) ]]
}
# The probes need Kueue's quota to match the fleet. With the default of 512 GPUs on the 16-node
# probes trace, Kueue would admit every job, and its jobs would queue at kube-scheduler instead.
if [ "${TRACE:-}" = mix-probes ] && ! fleet_quota "${nodes:-}" "${quota:-}"; then
  echo "TRACE=mix-probes needs -var nodes and -var gpuQuota as whole numbers with no leading" \
    "zero, nodes from 1 to 999999 and gpuQuota 8 times nodes;" \
    "got nodes=${nodes:-} gpuQuota=${quota:-}" >&2
  exit 1
fi
# QUEUES=account gives each account of the mixed trace its own ClusterQueue, weighted by
# -var inferenceWeight, researchWeight and tradingWeight, under fair sharing.
case ${QUEUES:-} in
  '')
    config=config-kueue.yaml
    queues=(team)
    ;;
  account)
    if [ "${TRACE:-mixed}" != mixed ]; then
      echo "QUEUES=account needs TRACE=mixed: every job needs an account for its queue" >&2
      exit 1
    fi
    # Fair sharing divides the Cohort's quota, so it has to match the fleet. With more GPUs than
    # the nodes hold, Kueue would admit the excess, and those jobs would queue at kube-scheduler.
    if ! fleet_quota "${nodes-64}" "${quota-512}"; then
      echo "QUEUES=account needs -var nodes and -var gpuQuota as whole numbers with no leading" \
        "zero, nodes from 1 to 999999 and gpuQuota 8 times nodes (64 and 512 unless set);" \
        "got nodes=${nodes-64} gpuQuota=${quota-512}" >&2
      exit 1
    fi
    config=config-kueue-accounts.yaml
    queues=(inference research trading)
    "${KUBECTL[@]}" delete cohorts.kueue.x-k8s.io mixed --ignore-not-found
    ;;
  *)
    echo "QUEUES=${QUEUES} is not supported; leave it unset for one queue, or use QUEUES=account" \
      >&2
    exit 1
    ;;
esac
# SubmitObj keeps an existing queue or Cohort, so a quota or weight from an earlier -var would stay,
# and the account LocalQueues would keep the ClusterQueue of the other mode.
"${KUBECTL[@]}" delete clusterqueues.kueue.x-k8s.io "${queues[@]}" --ignore-not-found
"${KUBECTL[@]}" delete localqueues.kueue.x-k8s.io -n default inference research trading \
  --ignore-not-found

# The day-long traces replay 60 times faster by default. mix-probes runs in real seconds, since the
# probes' grace periods are real seconds. A -speedup flag overrides either.
# TRACE=burst or TRACE=mix-probes replays that trace instead of run-mixed.yaml.
speedup=60
if [ "${TRACE:-}" = mix-probes ]; then
  speedup=1
fi
$REPO_HOME/bin/knavigator -speedup $speedup "$@" \
  -workflow "$REPO_HOME/resources/benchmarks/mixed/workflows/{config-nodes.yaml,${config},run-${TRACE:-mixed}.yaml}"
