#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the review threads on a pull request that need action, one JSON object per
# line. Usage: review_threads.sh <pr>. Only the comments of people with write access, of
# Sedosaur, and of the agents in AGENT_LOGINS (a JSON array) count, and it prints no
# other. A thread needs action when it is unresolved and the last of them is from
# Sedosaur or a person other than the pull request author. A reply from an agent ends
# the need. Exits non-zero and prints nothing when a permission cannot be read.

set -euo pipefail

PR=${1:?usage: review_threads.sh <pr>}
REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
AGENTS=${AGENT_LOGINS:-'["synnax-claude-code[bot]", "synnax-codex[bot]"]'}
HERE=$(dirname "$0")

# shellcheck disable=SC2016 # The GraphQL query uses GraphQL variables.
THREADS=$("$HERE/gh_api.sh" graphql --paginate -F p="$PR" -f o="${REPO%/*}" \
    -f r="${REPO#*/}" -f query='
query($o: String!, $r: String!, $p: Int!, $endCursor: String) {
  repository(owner: $o, name: $r) {
    pullRequest(number: $p) {
      author { login }
      reviewThreads(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved isOutdated path line
          comments(last: 100) { nodes { author { login __typename } body url } }
        }
      }
    }
  }
}' --jq '.data.repository.pullRequest as $pr | $pr.reviewThreads.nodes[]
    | select(.isResolved | not)
    | {id, isOutdated, path, line, by: $pr.author.login, comments: .comments.nodes}
    | tojson')
WRITERS=$(jq -r '.comments[].author | select(.__typename == "User") | .login' \
    <<< "$THREADS" | "$HERE/writers.sh")
# GraphQL gives a bot's login without its [bot] suffix, so a person can have the same
# login, and the type tells them apart.
jq -c --argjson writers "$WRITERS" --argjson agents "$AGENTS" '
    def reviewer: (.__typename == "User" and (.login | IN($writers[])))
        or (.__typename == "Bot" and .login == "sedosaur");
    def agent: .__typename == "Bot" and (.login | IN($agents[] | rtrimstr("[bot]")));
    .by as $by
    | .comments |= map(select(.author | reviewer or agent))
    | select(.comments[-1].author | reviewer and .login != $by)
    | del(.by)' <<< "$THREADS"
