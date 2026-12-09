#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Turns auto-merge on or off for a pull request. Usage: auto_merge.sh <pr_number>. It
# turns auto-merge on for a pull request into main or a release branch that is labeled
# review/bot, not review/human, and is not a draft. When a pull request stops
# qualifying, it turns off only auto-merge that the bot turned on; auto-merge that a
# person turned on stays on. GitHub does not allow auto-merge on a pull request in a
# stack, so the script leaves a stacked pull request unchanged. A closed or merged pull
# request needs no change, and GitHub rejects both calls on one. Prints the decision.
# A release branch requires a pull request to be up to date, so the script then updates
# a release pull request with auto-merge on that is behind. For a pull request labeled
# hold, it turns auto-merge off, whoever turned it on, and removes the pull request from
# the merge queue.

set -euo pipefail

PR=${1:?usage: auto_merge.sh <pr_number>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
BOT=${BOT:-synnax-claude-code[bot]}
API="$(dirname "$0")/gh_api.sh"
# shellcheck disable=SC2016 # The GraphQL queries use GraphQL variables.
QUEUED='query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { id mergeQueueEntry { position } }
  }
}'
# shellcheck disable=SC2016
DEQUEUE='mutation($id: ID!) {
  dequeuePullRequest(input: {id: $id}) { clientMutationId }
}'

# shellcheck disable=SC2016 # The jq program uses jq variables.
read -r state stacked want enabled ours held base < <(
    "$API" "repos/$REPO/pulls/$PR" --jq '[.labels[].name] as $l
        | (.draft == false and any($l[]; . == "review/bot")
            and all($l[]; . != "review/human")
            and (.base.ref == "main" or (.base.ref | startswith("release/"))))
          as $want
        | (.auto_merge.enabled_by.login == "'"$BOT"'") as $ours
        | "\(.state) \(.stack != null) \($want) \(.auto_merge != null) \($ours) "
            + "\(any($l[]; . == "hold")) " + .base.ref'
)
if [ "$state" != open ]; then
    echo "unchanged: the pull request is $state"
elif [ "$held" = true ]; then
    # The queue comes first: a merge group can merge while this runs.
    queued() {
        "$API" graphql -f query="$QUEUED" -f owner="${REPO%%/*}" \
            -f name="${REPO#*/}" -F number="$PR" \
            --jq '.data.repository.pullRequest | select(.mergeQueueEntry) | .id'
    }
    id=$(queued)
    removed=false
    for _ in 1 2 3; do
        [ -n "$id" ] || break
        removed=true
        if gh api graphql -f query="$DEQUEUE" -f id="$id" > /dev/null; then
            id=""
            break
        fi
        # A dequeue that fails can still land, so read the queue again.
        sleep "${DEQUEUE_DELAY:-5}"
        id=$(queued)
    done
    if [ -n "$id" ]; then
        echo "held: could not remove the pull request from the merge queue" >&2
        exit 1
    fi
    [ "$enabled" = false ] || gh pr merge "$PR" --repo "$REPO" --disable-auto
    if [ "$removed" = true ]; then
        echo "held: removed from the merge queue"
    else
        echo held
    fi
elif [ "$stacked" = true ]; then
    echo "unchanged: the pull request is in a stack"
elif [ "$want" = true ] && [ "$enabled" = false ]; then
    gh pr merge "$PR" --repo "$REPO" --auto --squash
    echo enabled
elif [ "$want" = false ] && [ "$ours" = true ]; then
    gh pr merge "$PR" --repo "$REPO" --disable-auto
    echo disabled
else
    echo unchanged
fi
if [ "$state" = open ] && [ "$stacked" = false ] && [[ $base == release/* ]]; then
    "$(dirname "$0")/update_behind.sh" "$base" "$PR"
fi
