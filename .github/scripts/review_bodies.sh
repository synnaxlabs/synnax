#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the review bodies on a pull request that need action, one JSON object per line.
# Usage: review_bodies.sh <pr>. A body needs action when a person other than the pull
# request author wrote it in a review that is not an approval and not dismissed. Review
# threads hold only the inline comments, so a body is work of its own. A bot comment
# holding "<!-- agent:review <id> -->" answers the review with that id.

set -euo pipefail

PR=${1:?usage: review_bodies.sh <pr>}
REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
GH_API="$(dirname "$0")/gh_api.sh"

REVIEWS=$(mktemp)
COMMENTS=$(mktemp)
trap 'rm -f "$REVIEWS" "$COMMENTS"' EXIT

AUTHOR=$("$GH_API" "repos/${REPO}/pulls/${PR}" --jq .user.login)
"$GH_API" "repos/${REPO}/pulls/${PR}/reviews?per_page=100" --paginate > "$REVIEWS"
"$GH_API" "repos/${REPO}/issues/${PR}/comments?per_page=100" --paginate > "$COMMENTS"

jq -nc --arg author "$AUTHOR" --slurpfile reviews "$REVIEWS" \
    --slurpfile comments "$COMMENTS" '
    [$comments | add // [] | .[] | select(.user.type == "Bot") | .body
        | scan("<!-- agent:review ([0-9]+) -->") | .[0]] as $answered
    | $reviews | add // [] | .[]
    | select(.user.type == "User" and .user.login != $author
        and (.state | IN("APPROVED", "DISMISSED", "PENDING") | not)
        and ((.body // "") | test("\\S"))
        and ((.id | tostring) | IN($answered[]) | not))
    | {id, author: .user.login, state, submitted_at, url: .html_url, body}'
