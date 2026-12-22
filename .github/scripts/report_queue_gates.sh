#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Reports the Review gate of each merge group that holds an agent pull request again.
# Usage: report_queue_gates.sh <pr>. A merge group gets its gate once, when it starts,
# so a review body that comes after that cannot stop it. Check - Review runs this when
# the gate of the head stops passing, and a group that fails its gate leaves the queue.
# An agent pull request is one that agent_gate.sh does not skip. Other pull requests
# keep the gate their group got.

set -euo pipefail

PR=${1:?usage: report_queue_gates.sh <pr>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
HERE=$(dirname "$0")
[[ $PR =~ ^[0-9]+$ ]] || {
    echo "pr must be a number" >&2
    exit 1
}

# The queue can drop a group while this runs, so report_queue_gate.sh reads each ref.
QUEUED=$("$HERE/gh_api.sh" \
    "repos/${REPO}/git/matching-refs/heads/gh-readonly-queue/" --paginate \
    --jq ".[] | select(.ref | test(\"/pr-${PR}-[0-9a-f]{40}$\"))
        | \"\(.ref | ltrimstr(\"refs/heads/\")) \(.object.sha)\"")
[ -n "$QUEUED" ] || exit 0
GATE=$("$HERE/agent_gate.sh" "$PR" shepherd -)
if [ "$GATE" != run ]; then
    echo "not an agent pull request: $GATE"
    exit 0
fi
while read -r ref sha; do
    "$HERE/report_queue_gate.sh" "$ref" "$sha"
done <<< "$QUEUED"
