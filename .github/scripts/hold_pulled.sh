#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Labels a pull request hold when a person removed it from the merge queue, so no bot
# adds it to the queue again. Usage: hold_pulled.sh <pr_number> <since>. It reads the
# first queue removal at or after <since> from the timeline, and polls for it, since
# the timeline shows a removal some seconds after the event. A removal by the queue or
# a bot gets no label. A person who moves an entry adds it again at once, so a pull
# request that a person added back gets no label. One that a bot added back gets the
# label, and Merge - Auto then removes it. After the label it comments who removed the
# pull request, and starts the Review gate and Merge - Auto, since a label that
# GITHUB_TOKEN adds starts no workflow. Prints the decision. Environment: GH_TOKEN,
# GITHUB_REPOSITORY, and REF (the branch to dispatch on).

set -euo pipefail

PR=${1:?usage: hold_pulled.sh <pr_number> <since>}
SINCE=${2:?usage: hold_pulled.sh <pr_number> <since>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
REF=${REF:?REF is not set}
POLLS=${HOLD_POLLS:-12}
DELAY=${HOLD_POLL_DELAY:-10}
API="$(dirname "$0")/gh_api.sh"
export SINCE

[[ $PR =~ ^[0-9]+$ ]] || {
    echo "pr must be a number" >&2
    exit 1
}
[[ $SINCE =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]] || {
    echo "since must be a UTC time like 2026-12-07T20:00:00Z" >&2
    exit 1
}

# shellcheck disable=SC2016 # The GraphQL query uses GraphQL variables.
QUERY='query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) { pullRequest(number: $number) {
    timelineItems(last: 10, itemTypes: [REMOVED_FROM_MERGE_QUEUE_EVENT,
      ADDED_TO_MERGE_QUEUE_EVENT]) {
      nodes {
        __typename
        ... on RemovedFromMergeQueueEvent {
          createdAt reason actor { __typename login }
        }
        ... on AddedToMergeQueueEvent { createdAt actor { __typename } }
      }
    }
  } }
}'
# shellcheck disable=SC2016 # The jq program uses jq variables.
JQ='.data.repository.pullRequest.timelineItems.nodes as $n
  | ([$n[] | select(.__typename == "RemovedFromMergeQueueEvent"
      and .createdAt >= env.SINCE)][0] // {}) as $r
  | ([$n[] | select(.__typename == "AddedToMergeQueueEvent"
      and $r.createdAt != null and .createdAt >= $r.createdAt)] | last // {}) as $a
  | "\($r.reason) \($r.actor.__typename) \($r.actor.login) \(
    $a.actor.__typename // "none")"'

reason=null
for ((poll = 1; poll <= POLLS; poll++)); do
    read -r reason kind login added < <("$API" graphql -f query="$QUERY" \
        -f owner="${REPO%%/*}" -f name="${REPO#*/}" -F number="$PR" --jq "$JQ")
    [ "$reason" = null ] || break
    ((poll == POLLS)) || sleep "$DELAY"
done
if [ "$reason" = null ]; then
    echo "unchanged: no queue removal since $SINCE"
    exit 0
fi
if [ "$reason" != manual ] || [ "$kind" != User ]; then
    echo "unchanged: the $kind $login removed it ($reason)"
    exit 0
fi
if [ "$added" = User ]; then
    echo "unchanged: a person added it back"
    exit 0
fi

"$API" "repos/$REPO/issues/$PR/labels" -f 'labels[]=hold' > /dev/null
gh api "repos/$REPO/issues/$PR/comments" -f body="<!-- queue:hold -->
$login removed this pull request from the merge queue, so it is on hold. No bot adds \
it to the queue again, and the Review gate stays pending. Remove the \`hold\` label to \
let it merge." > /dev/null
for workflow in check.review.yaml merge.auto.yaml; do
    "$API" "repos/$REPO/actions/workflows/$workflow/dispatches" -X POST \
        -f ref="$REF" -f "inputs[pr]=$PR"
done
echo "held: $login removed it"
