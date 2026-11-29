#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Checks the input of a Sedosaur dispatch, and reads its pull request. Reads
# GITHUB_REPOSITORY, PR, HEAD, BASE, POLICY, and REPLAY. Writes head, base, fork, and
# key, `<pr>:<base ref>`, to GITHUB_OUTPUT. GitHub does not check the input types of an
# API dispatch. On wrong input, or a pull request that does not exist, it writes why to
# the log and GITHUB_STEP_SUMMARY, writes refused=true, and exits 0. Any other API
# failure exits non-zero.

set -uo pipefail

GH_API="$(dirname "$0")/gh_api.sh"

refuse() {
    local text="Could not use the input of this dispatch. $1"
    echo "::warning::$text"
    echo "$text" >> "${GITHUB_STEP_SUMMARY:?}"
    echo "refused=true" >> "${GITHUB_OUTPUT:?}"
    exit 0
}

if ! [[ "${PR:-}" =~ ^[1-9][0-9]*$ ]]; then
    refuse "pr must be the number of a pull request."
fi
for sha in "${HEAD:-}" "${BASE:-}"; do
    if [ -n "$sha" ] && ! [[ "$sha" =~ ^[0-9a-f]{40}$ ]]; then
        refuse "head and base must be full commit SHAs."
    fi
done
if [ -n "${POLICY:-}" ] && { [ "${REPLAY:-}" != true ] ||
    ! [[ "$POLICY" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ ]]; }; then
    refuse "policy must name a branch or commit, and only for a replay."
fi

err=$(mktemp)
trap 'rm -f "$err"' EXIT
code=0
pr=$("$GH_API" "repos/${GITHUB_REPOSITORY:?}/pulls/$PR" 2> "$err") || code=$?
cat "$err" >&2
if ((code != 0)); then
    if grep -q "HTTP 404" "$err"; then
        refuse "Pull request $PR does not exist."
    fi
    exit "$code"
fi
jq -r --arg head "${HEAD:-}" --arg base "${BASE:-}" '
    "head=\(if $head == "" then .head.sha else $head end)",
    "base=\(if $base == "" then .base.sha else $base end)",
    "fork=\(.head.repo.full_name != .base.repo.full_name)",
    "key=\(.number):\(.base.ref)"
' <<< "$pr" >> "${GITHUB_OUTPUT:?}"
