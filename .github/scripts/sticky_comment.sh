#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Writes MESSAGE to the github-actions comment on pull request PR that ends with the
# marker of HEADER, and creates that comment when there is none. When ONLY_UPDATE is
# true, it does nothing when there is no comment. The marker is the same as the one of
# marocchino/sticky-pull-request-comment, so the script finds the comments it wrote.

set -euo pipefail

: "${PR:?}" "${HEADER:?}" "${MESSAGE:?}" "${GITHUB_REPOSITORY:?}"

gh_api="$(dirname "$0")/gh_api.sh"
marker="<!-- Sticky Pull Request Comment$HEADER -->"
# The command substitution drops trailing newlines, as the action trims its input.
body="$(printf '%s' "$MESSAGE")"$'\n'"$marker"
payload=$(mktemp)
trap 'rm -f "$payload"' EXIT
jq -n --arg body "$body" '{body: $body}' > "$payload"

filter='.[] | select(.user.login == "github-actions[bot]")'
filter+=" | select(.body | contains($(jq -n --arg m "$marker" '$m'))) | .id"
comments="repos/$GITHUB_REPOSITORY/issues/$PR/comments"
id=$("$gh_api" "$comments?per_page=100" --paginate --jq "$filter" | sed -n 1p)

if [ -n "$id" ]; then
    "$gh_api" "repos/$GITHUB_REPOSITORY/issues/comments/$id" -X PATCH \
        --input "$payload" > /dev/null
    echo "Updated comment $id"
elif [ "${ONLY_UPDATE:-false}" = true ]; then
    echo "No comment with header '$HEADER' to update"
else
    # A retried POST can post twice. That is rare, and the next run updates the first.
    "$gh_api" "$comments" -X POST --input "$payload" > /dev/null
    echo "Created a comment with header '$HEADER'"
fi
