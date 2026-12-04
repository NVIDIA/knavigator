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

REPO_HOME=$(readlink -f "$(dirname "$(readlink -f "$0")")/../../..")

usage() {
  echo "usage: $0 three-level|uneven|nvl72 <results-dir> [knavigator flags...]" >&2
  exit 2
}

[ $# -ge 2 ] && [ -n "$2" ] || usage
BLOCK=cloud.provider.com/topology-block
RACK=cloud.provider.com/topology-rack
NVL=cloud.provider.com/topology-nvlink-domain
HOST=kubernetes.io/hostname
# LEVELS is the shape's Topology, top level first. RACK_LABEL names the
# domain that the results' gpu_fragmentation_rack counts, and OTHER_LABELS the levels above it that
# manifest.json counts too. Shapes with a job that must wait end with the pending check.
case "$1" in
  three-level)
    LEVELS="$BLOCK,$RACK,$HOST"; RACK_LABEL=$RACK; OTHER_LABELS=$BLOCK
    PENDING=",check-pending-kueue.yaml" ;;
  uneven)
    LEVELS="$RACK,$HOST"; RACK_LABEL=$RACK; OTHER_LABELS=""
    PENDING="" ;;
  nvl72)
    LEVELS="$BLOCK,$NVL,$HOST"; RACK_LABEL=$NVL; OTHER_LABELS=$BLOCK
    PENDING=",check-pending-kueue.yaml" ;;
  *) usage ;;
esac
SHAPE=$1
RESULTS=$2
shift 2
# The workflows name their templates relative to the repository root, so the run starts there.
# A relative results dir is taken from the caller's directory first.
case "$RESULTS" in
  /*) ;;
  *) RESULTS="$PWD/${RESULTS#./}" ;;
esac
cd "$REPO_HOME"
WORKFLOWS="$REPO_HOME/resources/benchmarks/topology-shapes/workflows"

# The stall bound outlasts the quietest stretch of a run, the occupier's last minutes. Extra flags,
# such as -var, pass through.
"$REPO_HOME/bin/knavigator" -results "$RESULTS" -results.timeout 20m -results.stall 8m \
  -results.topology-labels "$OTHER_LABELS" -results.rack-label "$RACK_LABEL" \
  -var "levels=$LEVELS" "$@" \
  -workflow "$WORKFLOWS/{config-nodes-$SHAPE.yaml,config-kueue.yaml,run-$SHAPE.yaml$PENDING}"
