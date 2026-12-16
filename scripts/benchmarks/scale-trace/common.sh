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

# Sourced by the run-*.sh scripts. run_trace SCHEDULER [knavigator flags...] builds the fleet,
# configures the scheduler and replays the trace. PRESET=smoke, pressure, pressure-512 or mixed-1024
# loads resources/benchmarks/scale-trace/presets/$PRESET.env; environment variables and -var flags
# win over it. TRACE=NAME replays workflows/run-NAME.yaml instead of run-trace.yaml.

# shellcheck source=../common.sh
source "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../common.sh"
SUITE=$REPO_HOME/resources/benchmarks/scale-trace
if [[ -n ${PRESET:-} ]]; then
  while IFS='=' read -r name value; do
    if [[ $name =~ ^[A-Z_]+$ && -z ${!name+x} ]]; then export "$name=$value"; fi
  done <"$SUITE/presets/$PRESET.env"
fi

run_trace() {
  local scheduler=$1 name stock
  shift
  parse_args "$@"
  local workflows=("$SUITE/workflows/config-nodes.yaml" "$SUITE/workflows/config-$scheduler.yaml" "$SUITE/workflows/run-${TRACE:-trace}.yaml")
  local args=(-speedup "${SPEEDUP:-7}")
  # Knavigator rejects a -var that no workflow uses, so pass only the ones these workflows read.
  # The scheduler's own template wins over an exported BENCHMARK_TEMPLATE.
  for name in $(compgen -e | grep '^BENCHMARK_'); do
    if [[ $name != BENCHMARK_TEMPLATE ]] && grep -q "\${${name}[:}]" "${workflows[@]}"; then
      args+=(-var "$name=${!name}")
    fi
  done
  args+=(-var "BENCHMARK_TEMPLATE=$SUITE/templates/$scheduler/job.yaml")
  # The chart in this checkout adds a large fleet in steps; an older released chart may not.
  export KNAVIGATOR_VIRTUAL_NODES_CHART=${KNAVIGATOR_VIRTUAL_NODES_CHART:-$REPO_HOME/charts/virtual-nodes}

  # KWOK's own pod-complete stage would finish every Job pod at once, so it is swapped for the
  # benchmark's stage during the run and put back on exit. Without -results, knavigator exits
  # once the trace is submitted, and the pods still running then finish under the stock stage.
  stock=$(mktemp)
  # The server fields would make the restore look like an update of a deleted object.
  "${KUBECTL[@]}" get stages.kwok.x-k8s.io pod-complete -o yaml 2>/dev/null |
    sed -E '/^  (creationTimestamp|generation|resourceVersion|uid):/d' >"$stock" || :
  # shellcheck disable=SC2064 # expand now: the paths and kubectl flags are fixed for this run.
  trap "restore_stage '$stock'" EXIT
  "${KUBECTL[@]}" apply -f "$SUITE/kwok-stage.yaml"
  "${KUBECTL[@]}" delete stages.kwok.x-k8s.io pod-complete --ignore-not-found

  "$REPO_HOME/bin/knavigator" "${args[@]}" "${KNAV_ARGS[@]}" \
    -workflow "$SUITE/workflows/{config-nodes.yaml,config-$scheduler.yaml,run-${TRACE:-trace}.yaml}"
}

restore_stage() {
  "${KUBECTL[@]}" delete -f "$SUITE/kwok-stage.yaml" --ignore-not-found
  if [[ -s $1 ]]; then
    "${KUBECTL[@]}" apply -f "$1" && rm -f "$1" ||
      echo "Could not restore KWOK's pod-complete stage; it is saved in $1" >&2
  else
    rm -f "$1"
  fi
}
