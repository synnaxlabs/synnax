#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Checks out the branch of an open pull request. A pull request can close while its job
# waits for a runner. The script then checks out nothing, writes closed=true to
# GITHUB_OUTPUT, and succeeds. Usage: checkout_pull.sh <pr>.

set -euo pipefail

PR=${1:?usage: checkout_pull.sh <pr>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
GH_API="$(dirname "$0")/gh_api.sh"

exit_if_closed() {
    local state
    state=$("$GH_API" "repos/${REPO}/pulls/${PR}" --jq .state)
    [ "$state" = closed ] || return 0
    echo "::notice::Pull request #${PR} is no longer open, so no agent runs."
    echo "closed=true" >> "${GITHUB_OUTPUT:-/dev/null}"
    exit 0
}

exit_if_closed
code=0
gh pr checkout "$PR" || code=$?
[ "$code" -ne 0 ] || exit 0
# A merge between the read and the checkout deletes the branch.
exit_if_closed
exit "$code"
