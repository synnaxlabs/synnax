#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Holds the CI of a branch that Agent - Issue pushed until a maintainer approves its
# head, by the same rule as a fork. Usage: hold_issue_branch.sh <pr_number> <sha>
# <head_ref>. Exits 0 for any other branch and for an approved head. For a head that
# waits, it writes held=true to GITHUB_OUTPUT and exits 1. Each push needs a new
# approval.

set -euo pipefail

USAGE="usage: hold_issue_branch.sh <pr_number> <sha> <head_ref>"
PR=${1:?$USAGE}
SHA=${2:?$USAGE}
REF=${3:?$USAGE}

if [[ $REF != agent/issue-* ]]; then
    exit 0
fi
APPROVED=$("$(dirname "$0")/fork_approved.sh" "$PR" "$SHA")
if [ "$APPROVED" = true ]; then
    exit 0
fi
echo "held=true" >> "${GITHUB_OUTPUT:-/dev/null}"
echo "::error::An agent wrote ${REF} from an issue. A maintainer reads the diff," \
    "approves ${SHA}, and then reruns the failed jobs of this run."
exit 1
