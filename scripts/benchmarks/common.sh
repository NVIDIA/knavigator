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

# Sourced by the run scripts one directory down. Workflows name their templates relative to the
# repository, so the script moves there.

REPO_HOME=$(readlink -f "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../..")
CALLER_DIR=$PWD
cd "$REPO_HOME" || exit

# KNAV_ARGS gets the knavigator flags with a relative -results made absolute, since the script
# runs from the repository. KUBECTL targets the cluster that -kubeconfig and -kubectx name.
parse_args() {
  KNAV_ARGS=() KUBECTL=(kubectl)
  while (($#)); do
    local flag=$1 value=
    shift
    case $flag in
      -results=* | --results=* | -kubeconfig=* | --kubeconfig=* | -kubectx=* | --kubectx=*)
        value=${flag#*=} flag=${flag%%=*} ;;
      -results | --results | -kubeconfig | --kubeconfig | -kubectx | --kubectx)
        (($#)) || { echo "$flag needs a value" >&2 && exit 1; }
        value=$1 && shift ;;
      *)
        KNAV_ARGS+=("$flag") && continue ;;
    esac
    case $flag in
      *results) [[ $value == /* ]] || value=$CALLER_DIR/$value ;;
      *kubeconfig) [[ $value == /* ]] || value=$CALLER_DIR/$value && KUBECTL+=(--kubeconfig "$value") ;;
      *kubectx) KUBECTL+=(--context "$value") ;;
    esac
    KNAV_ARGS+=("$flag" "$value")
  done
}
