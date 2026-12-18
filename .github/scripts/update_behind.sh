#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Updates each open pull request into a branch that has auto-merge on and is behind the
# branch. Usage: update_behind.sh <branch> [pr_number]. With a pull request number, it
# checks only that pull request. GitHub auto-merge never updates a branch, so a behind
# pull request stalls when its base requires it to be up to date. The script skips a
# pull request in a stack and one that conflicts with its base, which needs a person.
# Another failure does not stop the rest, but the script fails at the end. Prints one
# decision for each pull request.

set -euo pipefail

BRANCH=${1:?usage: update_behind.sh <branch> [pr_number]}
PR=${2:-}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
api="$(dirname "$0")/gh_api.sh"

pulls=$("$api" "repos/$REPO/pulls" -X GET -f base="$BRANCH" -f state=open \
    -f per_page=100 --paginate --jq '.[] | select(.auto_merge != null)
        | "\(.number) \(.head.sha)"')
failed=0
while read -r pr head; do
    [ -n "$pr" ] && [ "${PR:-$pr}" = "$pr" ] || continue
    if ! stacked=$("$(dirname "$0")/stacked.sh" "$pr"); then
        echo "#$pr failed"
        failed=1
        continue
    fi
    if [ "$stacked" = true ]; then
        echo "#$pr unchanged: the pull request is in a stack"
        continue
    fi
    if ! behind=$("$api" "repos/$REPO/compare/$BRANCH...$head" --jq .behind_by); then
        echo "#$pr failed"
        failed=1
    elif [ "$behind" = 0 ]; then
        echo "#$pr unchanged: the pull request is up to date"
    elif out=$("$api" "repos/$REPO/pulls/$pr/update-branch" -X PUT \
        -f expected_head_sha="$head" 2>&1); then
        echo "#$pr updated"
    elif grep -q "merge conflict" <<< "$out"; then
        echo "#$pr unchanged: the pull request conflicts with $BRANCH"
    else
        echo "$out" >&2
        echo "#$pr failed"
        failed=1
    fi
done <<< "$pulls"
exit "$failed"
