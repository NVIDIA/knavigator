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

# Tests for hack/verify-coverage.sh. The cases run the script on hand-written
# coverage profiles of a throwaway Go module, whose four statements make the
# totals easy to work out, and compare the exit code and the exact output.
#
# Usage: hack/verify-coverage_test.sh

set -o errexit -o nounset -o pipefail

script_dir=$(cd "$(dirname "$0")" && pwd)
subject="$script_dir/verify-coverage.sh"

work=$(mktemp -d "${TMPDIR:-/tmp}/verify-coverage.XXXXXX")
trap 'rm -rf "$work"' EXIT

failures=0

# The module: One has 1 statement, Two has 2 and Three has 1.
mod="$work/mod"
mkdir -p "$mod"
printf 'module example.com/covtest\n\ngo 1.22\n' >"$mod/go.mod"
cat >"$mod/cov.go" <<'EOF'
package covtest

func One() int {
	return 1
}

func Two() int {
	x := 2
	return x
}

func Three() int {
	return 3
}
EOF

# profile NAME writes stdin, after the mode line, to a profile and prints its
# path. Each line is a block: position, statement count, execution count.
profile() {
	{ echo 'mode: atomic'; cat; } >"$work/$1"
	echo "$work/$1"
}

# One and Two ran: 3 of 4 statements, 75.0%.
p75=$(profile p75.out <<'EOF'
example.com/covtest/cov.go:4.2,5.1 1 1
example.com/covtest/cov.go:8.2,10.1 2 1
example.com/covtest/cov.go:13.2,14.1 1 0
EOF
)

# indent prefixes each line of stdin so expected and actual output stand out.
indent() {
	sed 's/^/    | /'
}

# compare NAME WANT_RC WANT_OUTPUT GOT_RC GOT_OUTPUT records one case. A
# WANT_OUTPUT ending in "*" matches any output that starts with the rest.
compare() {
	local name=$1 want_rc=$2 want_out=$3 got_rc=$4 got_out=$5 match=no
	if [[ $want_out == *'*' ]]; then
		[[ $got_out == "${want_out%\*}"* ]] && match=yes
	else
		[[ $got_out == "$want_out" ]] && match=yes
	fi
	if [[ $got_rc -eq $want_rc && $match == yes ]]; then
		echo "ok   $name"
		return
	fi
	failures=$((failures + 1))
	echo "FAIL $name"
	echo "  want rc=$want_rc, output:"
	echo "$want_out" | indent
	echo "  got rc=$got_rc, output:"
	echo "$got_out" | indent
}

# expect NAME WANT_RC WANT_OUTPUT ARGS... runs the script with ARGS in the
# module directory and compares the exit code and the combined stdout and
# stderr with the expected values.
expect() {
	local name=$1 want_rc=$2 want_out=$3 got_out got_rc=0
	shift 3
	got_out=$(cd "$mod" && "$subject" "$@" 2>&1) || got_rc=$?
	compare "$name" "$want_rc" "$want_out" "$got_rc" "$got_out"
}

below() {
	echo "FAIL: total coverage $1% is below the floor of $2%. Add tests for the code you change; make coverage prints coverage per function."
}

# The total is compared with the floor as a number: equal passes, and "8" is
# below 75.0 although it sorts after it as text.
expect "total above the floor passes" 0 "OK: total coverage 75.0% meets the floor of 74%." "$p75" 74
expect "total equal to the floor passes" 0 "OK: total coverage 75.0% meets the floor of 75%." "$p75" 75
expect "floor with decimals equal to the total passes" 0 "OK: total coverage 75.0% meets the floor of 75.0%." "$p75" 75.0
expect "floor 8 compares as a number" 0 "OK: total coverage 75.0% meets the floor of 8%." "$p75" 8
expect "total below the floor fails" 1 "$(below 75.0 76)" "$p75" 76
expect "total 0.1 below a decimal floor fails" 1 "$(below 75.0 75.1)" "$p75" 75.1
expect "floor 100 fails below 100%" 1 "$(below 75.0 100)" "$p75" 100

# go test -coverpkg writes each block once per test binary; the copies merge,
# so a block counts as covered when any binary ran it. Summing the lines
# instead would give 3 of 8 statements, 37.5%.
dup=$(profile dup.out <<'EOF'
example.com/covtest/cov.go:4.2,5.1 1 1
example.com/covtest/cov.go:8.2,10.1 2 0
example.com/covtest/cov.go:13.2,14.1 1 0
example.com/covtest/cov.go:4.2,5.1 1 0
example.com/covtest/cov.go:8.2,10.1 2 3
example.com/covtest/cov.go:13.2,14.1 1 0
EOF
)
expect "blocks repeated by several test binaries merge" 0 "OK: total coverage 75.0% meets the floor of 75%." "$dup" 75

# A profile with no blocks is 0.0%, so any floor above 0 fails.
empty=$(profile empty.out </dev/null)
expect "profile with no blocks is 0.0%" 1 "$(below 0.0 1)" "$empty" 1

# Usage errors and profiles that cannot be read exit 2.
usage="Usage: hack/verify-coverage.sh PROFILE FLOOR"
expect "no arguments is a usage error" 2 "$usage"
expect "one argument is a usage error" 2 "$usage" "$p75"
expect "three arguments is a usage error" 2 "$usage" "$p75" 75 76
expect "floor with a percent sign is a usage error" 2 "verify-coverage: FLOOR must be a number such as 75 or 75.5, got \"75%\"" "$p75" 75%
expect "empty floor is a usage error" 2 "verify-coverage: FLOOR must be a number such as 75 or 75.5, got \"\"" "$p75" ''
expect "missing profile is an error" 2 "verify-coverage: $work/none.out is not a readable file; run make test first" "$work/none.out" 75
expect "directory as profile is an error" 2 "verify-coverage: $work is not a readable file; run make test first" "$work" 75

printf 'not a profile\n' >"$work/bad.out"
expect "malformed profile is an error" 2 "verify-coverage: go tool cover -func=$work/bad.out failed:*" "$work/bad.out" 75

# go tool cover finds the packages a profile names from the current
# directory, so a run outside the module is an error, not a pass.
got_rc=0
got_out=$(cd "$work" && "$subject" "$p75" 75 2>&1) || got_rc=$?
compare "run outside the module is an error" 2 "verify-coverage: go tool cover -func=$p75 failed:*" "$got_rc" "$got_out"

if [[ $failures -ne 0 ]]; then
	echo "$failures case(s) failed"
	exit 1
fi
echo "all cases passed"
