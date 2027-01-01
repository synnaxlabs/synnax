#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints "<mark> <time>" for pull request PR: "human" while it waits on a human review,
# "none" otherwise, and the Unix time just before the pull request was read. It waits on
# a human while it has the review/human label and Sedosaur scored its head 5/5. The
# preview host keeps the newest mark, so runs that finish out of order cannot undo one.
# It fails when a read fails, rather than guess.

set -euo pipefail

: "${PR:?}" "${GITHUB_REPOSITORY:?}"

gh_api="$(dirname "$0")/gh_api.sh"
at=$(date +%s)
pull=$("$gh_api" "repos/$GITHUB_REPOSITORY/pulls/$PR" --jq '"\(.head.sha) \(.base.ref) \(
    any(.labels[]; .name == "review/human"))"')
read -r head base human <<< "$pull"
mark=none
if [[ $human == true ]]; then
    export KEY="$PR:$base"
    # Sedosaur edits the pull request body, which starts a mark, just before its check
    # run completes. The title has the score by then, so this reads no conclusion.
    runs="repos/$GITHUB_REPOSITORY/commits/$head/check-runs"
    title=$("$gh_api" "$runs?check_name=Sedosaur%20Review&filter=all&per_page=100" \
        --jq '[.check_runs[] | select(.app.slug == "sedosaur"
            and .external_id == env.KEY)] | max_by(.started_at).output.title // ""')
    if [[ $title == "Confidence Score: 5/5" ]]; then mark=human; fi
fi
echo "$mark $at"
