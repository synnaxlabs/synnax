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
# Usage: review_bodies.sh <pr>. A body needs action when a person with write access,
# other than the pull request author, wrote it in a review that is not dismissed. An
# approval counts, since its body can hold a nit. Review threads hold only the inline
# comments, so a body is work of its own. "changed" is the time of the last edit, or of
# the review when nobody edited it. A bot comment holding "<!-- agent:review <id>
# <changed> -->" answers that version of the body. It records the version the agent read,
# since a person can edit the body while the agent works. Exits non-zero and prints
# nothing when a permission cannot be read.

set -euo pipefail

PR=${1:?usage: review_bodies.sh <pr>}
REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
HERE=$(dirname "$0")
GH_API="$HERE/gh_api.sh"

REVIEWS=$(mktemp)
COMMENTS=$(mktemp)
trap 'rm -f "$REVIEWS" "$COMMENTS"' EXIT

# The REST reviews endpoint gives no edit time.
# shellcheck disable=SC2016 # The GraphQL query uses GraphQL variables.
"$GH_API" graphql --paginate -F p="$PR" -f o="${REPO%/*}" -f r="${REPO#*/}" -f query='
query($o: String!, $r: String!, $p: Int!, $endCursor: String) {
  repository(owner: $o, name: $r) {
    pullRequest(number: $p) {
      author { login }
      reviews(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          databaseId state body url submittedAt lastEditedAt
          author { login __typename }
        }
      }
    }
  }
}' > "$REVIEWS"
"$GH_API" "repos/${REPO}/issues/${PR}/comments?per_page=100" --paginate > "$COMMENTS"

BODIES=$(jq -nc --slurpfile pages "$REVIEWS" --slurpfile comments "$COMMENTS" '
    [$comments | add // [] | .[] | select(.user.type == "Bot")
        | .body | scan("<!-- agent:review ([0-9]+) (\\S+) -->")
        | {id: .[0], changed: .[1]}] as $answers
    | $pages[0].data.repository.pullRequest.author.login as $author
    | $pages[] | .data.repository.pullRequest.reviews.nodes[]
    | (.lastEditedAt // .submittedAt) as $changed
    | (.databaseId | tostring) as $id
    | select(.author.__typename == "User" and .author.login != $author
        and (.state | IN("DISMISSED", "PENDING") | not)
        and ((.body // "") | test("\\S"))
        and (any($answers[]; .id == $id and .changed >= $changed) | not))
    | {id: .databaseId, author: .author.login, state, changed: $changed, url, body}')
WRITERS=$(jq -r .author <<< "$BODIES" | "$HERE/writers.sh")
jq -c --argjson writers "$WRITERS" 'select(.author | IN($writers[]))' <<< "$BODIES"
