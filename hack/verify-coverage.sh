#!/usr/bin/env bash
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

# Fails when the total statement coverage in a Go coverage profile is below a
# floor. The total is the last line of "go tool cover -func", the number
# "make coverage" prints. go tool cover finds the packages the profile names
# from the current directory, so run this from the module root.
#
# Usage: hack/verify-coverage.sh PROFILE FLOOR
# FLOOR is a percentage without the "%", such as 75 or 75.5.
# Exit codes: 0 total at or above the floor, 1 below it, 2 usage error or a
# profile that cannot be read.

set -o errexit -o nounset -o pipefail

if [[ $# -ne 2 ]]; then
	echo "Usage: hack/verify-coverage.sh PROFILE FLOOR" >&2
	exit 2
fi
profile=$1
floor=$2

number='^[0-9]+(\.[0-9]+)?$'
if [[ ! $floor =~ $number ]]; then
	echo "verify-coverage: FLOOR must be a number such as 75 or 75.5, got \"$floor\"" >&2
	exit 2
fi
if [[ ! -f $profile || ! -r $profile ]]; then
	echo "verify-coverage: $profile is not a readable file; run make test first" >&2
	exit 2
fi

if ! report=$(go tool cover -func="$profile" 2>&1); then
	echo "verify-coverage: go tool cover -func=$profile failed:" >&2
	echo "$report" >&2
	exit 2
fi

# The last line reads "total:", "(statements)" and the percentage, such as
# "75.8%", separated by tabs.
total=$(awk '$1 == "total:" { sub(/%$/, "", $3); print $3 }' <<<"$report")
if [[ ! $total =~ $number ]]; then
	echo "verify-coverage: no total in the output of go tool cover -func=$profile:" >&2
	echo "$report" >&2
	exit 2
fi

# Compare as numbers: as text, "8" sorts after "75.0". POSIX awk already
# treats -v values that look like numbers as numbers; adding 0 makes that
# explicit.
if awk -v total="$total" -v floor="$floor" 'BEGIN { exit !(total + 0 < floor + 0) }'; then
	echo "FAIL: total coverage $total% is below the floor of $floor%. Add tests for the code you change; make coverage prints coverage per function."
	exit 1
fi
echo "OK: total coverage $total% meets the floor of $floor%."
