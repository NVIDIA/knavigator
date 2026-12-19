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

# Runs the placement check on Kueue for each level of a topograph model, such as domain and
# tier0. The model can live outside the repository. Kueue holds a node by its cordon.
set -e

REPO_HOME=$(readlink -f "$(dirname "$(readlink -f "$0")")/../../..")

usage() {
  echo "usage: $0 <model.yaml> [level...] [-- knavigator flags...]" >&2
  echo "levels default to: domain tier0" >&2
  exit 2
}

[ $# -ge 1 ] || usage
MODEL=$(readlink -f "$1")
shift
LEVELS=()
while [ $# -gt 0 ] && [ "$1" != "--" ]; do LEVELS+=("$1"); shift; done
[ "$1" = "--" ] && shift
[ ${#LEVELS[@]} -ne 0 ] || LEVELS=(domain tier0)

# The workflows name their templates relative to the repository root.
cd "$REPO_HOME"
SHAPES="$REPO_HOME/resources/benchmarks/topology-shapes/workflows"
WORKFLOWS="$REPO_HOME/resources/benchmarks/topology-model/workflows"

# The nodes come first, so each level's groups can be checked. Its run takes the extra flags but
# not -var, which only the placement check uses and the unused-var check would reject.
node_flags=()
skip=
for flag in "$@"; do
  if [ -n "$skip" ]; then skip=; continue; fi
  case "$flag" in
    -var | --var) skip=1 ;;
    -var=* | --var=*) ;;
    *) node_flags+=("$flag") ;;
  esac
done
"$REPO_HOME/bin/knavigator" -topology "$MODEL" "${node_flags[@]}" -workflow "$WORKFLOWS/config-nodes.yaml"

for level in "${LEVELS[@]}"; do
  # Kueue groups by the label topograph sets for the level. Sub-domain names need only be unique
  # within their domain, so Kueue's Topology has the domain above them.
  parent=
  case "$level" in
    domain) label=accelerator.topograph.run/domain ;;
    subdomain) label=accelerator.topograph.run/sub-domain parent=accelerator.topograph.run/domain, ;;
    tier[0-9]*) label=fabric.topograph.run/tier-${level#tier} ;;
    *) usage ;;
  esac
  echo "== $level ($label)"
  # The check needs a second group and two nodes in group 0, or a gang that ignores topology
  # passes too. kubectl uses the current context, as knavigator does without -kubeconfig.
  index=topology.knavigator.nvidia.com/$level
  if [ "$(kubectl get nodes -l "$index=0" -o name | wc -l)" -lt 2 ] ||
    [ "$(kubectl get nodes -l "$index=1" -o name | wc -l)" -lt 1 ]; then
    echo "level $level needs two groups and two nodes in group 0" >&2
    exit 1
  fi
  # Each level needs its own Kueue Topology. Without -results, -cleanup would delete the queues
  # after config-kueue.yaml, so the script removes them itself.
  kubectl delete -n default localqueue topology-shapes --ignore-not-found
  kubectl delete clusterqueue,resourceflavor,topology topology-shapes --ignore-not-found
  "$REPO_HOME/bin/knavigator" -topology "$MODEL" \
    -var "level=$level" -var "group_label=$label" \
    -var "job_template=resources/benchmarks/topology-shapes/templates/kueue/job.yaml" \
    -var "levels=$parent$label,kubernetes.io/hostname" \
    -var "hold={spec: {unschedulable: true}}" -var "free={spec: {unschedulable: false}}" "$@" \
    -workflow "$SHAPES/config-kueue.yaml,$WORKFLOWS/run-placement.yaml"
done
