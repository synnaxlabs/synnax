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
# review/bot, not review/human or agent/needs-human, and is not a draft. The agents
# stopped on an agent/needs-human pull request, so a person merges it. It also turns
# auto-merge on for a review/human pull request that the bot or Dependabot opened, once
# a maintainer approved its head commit and no maintainer's last review of the head
# requests changes. When the approval stops holding, after a push or a request for
# changes, it turns that auto-merge off and removes the pull request from the merge
# queue. It removes a bot pull request that a maintainer queued by hand only when a
# maintainer's last review requests changes. A maintainer is a person with write access,
# and only the last approval or request for changes of each on the head counts. A
# review/human pull request that a person opened stays as its author left it. When a
# pull request stops qualifying, it turns off only auto-merge that the bot turned on;
# auto-merge that a person turned on stays on. GitHub does not allow auto-merge on a
# pull request in a stack, so the script leaves a stacked pull request unchanged. A
# closed or merged pull request needs no change, and GitHub rejects both calls on one.
# Prints the decision. A release branch requires a pull request to be up to date, so the
# script then updates a release pull request with auto-merge on that is behind. For a
# pull request labeled hold, it turns auto-merge off, whoever turned it on, and removes
# the pull request from the merge queue.

set -euo pipefail

PR=${1:?usage: auto_merge.sh <pr_number>}
TRY=${2:-1} # Only enable passes this, when it starts the script again.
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
read -r state want approvable enabled ours held dependabot head base < <(
    "$API" "repos/$REPO/pulls/$PR" --jq '[.labels[].name] as $l
        | (.draft == false
            and (.base.ref == "main" or (.base.ref | startswith("release/"))))
          as $eligible
        | ($eligible and any($l[]; . == "review/bot")
            and all($l[]; . != "review/human" and . != "agent/needs-human")) as $want
        | ($eligible and any($l[]; . == "review/human")
            and (.user.login | IN("'"$BOT"'", "dependabot[bot]"))) as $approvable
        | (.auto_merge.enabled_by.login == "'"$BOT"'") as $ours
        | "\(.state) \($want) \($approvable) "
            + "\(.auto_merge != null) \($ours) \(any($l[]; . == "hold")) "
            + "\(.user.login == "dependabot[bot]") \(.head.sha) " + .base.ref'
)

# Sets want to true when a maintainer approved the head and no maintainer's last review
# of the head requests changes. Sets blocked to true when a maintainer's last review of
# any commit requests changes.
check_approval() {
    local verdicts login on_head last permission approved=false
    # Pages come oldest first, and jq sees one page at a time, so awk keeps the last
    # verdict.
    verdicts=$("$API" "repos/$REPO/pulls/$PR/reviews?per_page=100" --paginate \
        --jq '.[] | select(.user.type == "User"
            and (.state == "APPROVED" or .state == "CHANGES_REQUESTED"))
            | "\(.user.login) \(.state) \(.commit_id)"')
    while read -r login on_head last; do
        permission=$("$API" "repos/$REPO/collaborators/$login/permission" \
            --jq .permission)
        case $permission in
            admin | write) ;;
            *) continue ;;
        esac
        [ "$last" != CHANGES_REQUESTED ] || blocked=true
        case $on_head in
            APPROVED) approved=true ;;
            CHANGES_REQUESTED) return 0 ;;
        esac
    done < <(awk -v head="$head" 'NF {
            last[$1] = $2
            if ($3 == head) on_head[$1] = $2
        }
        END { for (l in last) print l, (l in on_head ? on_head[l] : "-"), last[l] }' \
        <<< "$verdicts")
    want=$approved
}

# Removes the pull request from the merge queue and sets removed to true when it was
# queued. Exits 1 when it stays queued.
dequeue() {
    local id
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
            return 0
        fi
        # A dequeue that fails can still land, so read the queue again.
        sleep "${DEQUEUE_DELAY:-5}"
        id=$(queued)
    done
    if [ -n "$id" ]; then
        echo "could not remove the pull request from the merge queue" >&2
        exit 1
    fi
}

# Turns auto-merge on. GitHub refuses it to an App without the workflows permission when
# the pull request changes a workflow, and this App has none. A pull request that joins
# a stack after the stack read is left unchanged, as a stacked one is. So is one whose
# base changed after the read to a branch that is not main or a release branch, and a
# Dependabot one that changes a workflow, which a person queues. GitHub can time out
# while it looks for workflow changes. The script then starts again, up to 3 tries in
# all, since the try can have landed and the labels, head, or base can have changed.
enable() {
    local out now
    if ((TRY > 3)); then
        echo "GitHub timed out on all 3 tries to turn on auto-merge" >&2
        exit 1
    fi
    out=$(gh pr merge "$PR" --repo "$REPO" --auto --squash 2>&1) && return 0
    echo "$out" >&2
    if grep -q 'Unable to determine if workflow .* due to timeout' <<< "$out"; then
        sleep "${ENABLE_DELAY:-5}"
        exec "$BASH" "$0" "$PR" $((TRY + 1))
    fi
    if grep -q 'not supported for stacked pull requests' <<< "$out"; then
        echo "::notice::unchanged: the pull request is in a stack"
        exit 0
    fi
    if grep -q 'Protected branch rules not configured' <<< "$out"; then
        now=$("$API" "repos/$REPO/pulls/$PR" --jq .base.ref)
        if [ "$now" != main ] && [[ $now != release/* ]]; then
            echo "::notice::unchanged: the base changed to $now"
            exit 0
        fi
    fi
    # shellcheck disable=SC2016 # The backticks are literal.
    if grep -q 'without `workflows` permission' <<< "$out"; then
        if [ "$dependabot" = true ]; then
            echo "::notice::unchanged: a person queues an update of a workflow"
            exit 0
        fi
        echo "::error::The ${BOT%\[bot\]} App has no workflows permission, so it" \
            "cannot turn on auto-merge for a pull request that changes a workflow." \
            "Turn auto-merge on by hand, or give the App the workflows permission" \
            "and request it in the token step of merge.auto.yaml."
    fi
    exit 1
}

blocked=false
stacked=false
if [ "$state" = open ] && [ "$held" = false ]; then
    stacked=$("$(dirname "$0")/stacked.sh" "$PR")
    if [ "$stacked" = false ] && [ "$approvable" = true ]; then
        check_approval
    fi
fi
if [ "$state" != open ]; then
    echo "unchanged: the pull request is $state"
elif [ "$held" = true ]; then
    dequeue
    [ "$enabled" = false ] || gh pr merge "$PR" --repo "$REPO" --disable-auto
    if [ "$removed" = true ]; then
        echo "held: removed from the merge queue"
    else
        echo held
    fi
elif [ "$stacked" = true ]; then
    echo "::notice::unchanged: the pull request is in a stack"
elif [ "$approvable" = true ] && [ "$want" = false ] \
    && { [ "$ours" = true ] || [ "$blocked" = true ]; }; then
    dequeue
    [ "$ours" = false ] || gh pr merge "$PR" --repo "$REPO" --disable-auto
    if [ "$removed" = true ]; then
        echo "disabled: removed from the merge queue"
    elif [ "$ours" = true ]; then
        echo disabled
    else
        echo unchanged
    fi
elif [ "$want" = true ] && [ "$enabled" = false ]; then
    enable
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
