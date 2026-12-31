#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Decides the Review gate commit status for a pull request. Usage: check_review.sh
# <pr_number>. Prints "<state>\t<description>\t<head>" where state is pending, failure,
# or success, and head is the commit it judged. A pull request with the hold label stays
# pending. A pull request needs one tier label and a Sedosaur 5/5 of the head. A pull
# request Dependabot opened and wrote every commit of passes without a review. While a
# bot's auto-merge is on for a review/human one, a maintainer must approve its head. A
# fork also needs a signed contributor license agreement and a maintainer's approval of
# the head. A pull request that Agent - Shepherd works on also needs an agent answer to
# each review body from a person with write access. Exits non-zero only when the GitHub
# API fails.

# shellcheck disable=SC2016 # The GraphQL queries and jq programs use their variables.
set -euo pipefail

PR=${1:?usage: check_review.sh <pr_number>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
HERE=$(dirname "$0")
GH_API="$HERE/gh_api.sh"

report() {
    printf '%s\t%s\t%s\n' "$1" "$2" "$HEAD"
    exit 0
}

# GraphQL reads the pull request, since its limit is apart from the REST limit. The
# check runs stay on REST: with the workflow token, GraphQL shows no Sedosaur suites.
PULL_QUERY='query($owner: String!, $name: String!, $pr: Int!) {
    repository(owner: $owner, name: $name) { pullRequest(number: $pr) {
        headRefOid baseRefName isCrossRepository
        author { __typename login }
        autoMergeRequest { enabledBy { __typename } }
        labels(first: 100) { nodes { name } } } } }'
PULL=$("$GH_API" graphql -f query="$PULL_QUERY" -f owner="${REPO%%/*}" \
    -f name="${REPO#*/}" -F pr="$PR" --jq '.data.repository.pullRequest
        | "\(.headRefOid) \(.baseRefName) \(.isCrossRepository) \(
            (.author.login // "ghost") + (if .author.__typename == "Bot"
            then "[bot]" else "" end)) \(any(.labels.nodes[]; .name == "hold")) \(
            .autoMergeRequest.enabledBy.__typename == "Bot") \(
            [.labels.nodes[].name | select(startswith("review/"))] | join(","))"')
read -r HEAD BASE FORK AUTHOR HOLD BOT_MERGE TIER <<< "$PULL"

# No path can merge or queue a held pull request.
if [ "$HOLD" = true ]; then
    report pending "held: remove the hold label to merge"
fi

# Git author emails are free to set, so a commit counts as Dependabot's only when GitHub
# also signed and committed it.
if [ "$AUTHOR" = "dependabot[bot]" ]; then
    OTHERS=$("$GH_API" "repos/${REPO}/pulls/${PR}/commits?per_page=100" --paginate \
        --jq '.[] | select(.author.login != "dependabot[bot]"
            or .committer.login != "web-flow"
            or .commit.verification.verified != true) | .sha')
    if [ -z "$OTHERS" ]; then
        # A push by Dependabot starts no workflow, so auto-merge from an approval of an
        # earlier head stays on until the next Relay - Sweep.
        if [ "$BOT_MERGE" = true ] && [ "$TIER" = review/human ]; then
            APPROVED=$("$HERE/fork_approved.sh" "$PR" "$HEAD")
            if [ "$APPROVED" != true ]; then
                report pending "waiting for a maintainer to approve the head"
            fi
        fi
        report success "Dependabot wrote every commit"
    fi
fi

case "$TIER" in
    review/bot | review/human) ;;
    *) report pending "waiting for one label: review/bot or review/human" ;;
esac

if [ "$FORK" = true ]; then
    CLA=$("$GH_API" "repos/${REPO}/commits/${HEAD}/status" \
        --jq '[.statuses[] | select(.context == "license/cla")][0].state // "none"')
    if [ "$CLA" != success ]; then
        report pending "waiting for the contributor license agreement"
    fi
    APPROVED=$("$HERE/fork_approved.sh" "$PR" "$HEAD")
    if [ "$APPROVED" != true ]; then
        report pending "waiting for a maintainer to approve the head"
    fi
fi

# Only a review of the head counts. A push after the review starts a new one. When the
# push leaves the diff the same, it gets the last review at once, and changes of the
# base outside the diff are left to CI. The newest review of this pull request and base
# decides, since a commit can head two pull requests and a rerun must not be shadowed by
# an earlier success. Only the Sedosaur app can write its check runs, so the score in
# the title is its own.
export KEY="${PR}:${BASE}"
RUNS="repos/${REPO}/commits/${HEAD}/check-runs"
REVIEW=$("$GH_API" "${RUNS}?check_name=Sedosaur%20Review&filter=all&per_page=100" \
    --jq '[.check_runs[] | select(.app.slug == "sedosaur" and .external_id == env.KEY)]
        | max_by(.started_at) // {}
        | "\(.conclusion // "none") \(.output.title // ""
            | capture("^Confidence Score: (?<n>[0-9])/5$").n // "none")"')
read -r CONCLUSION SCORE <<< "$REVIEW"
case "$CONCLUSION:$SCORE" in
    none:*) report pending "waiting for the Sedosaur review of the head" ;;
    success:5) ;;
    success:none) report failure "Sedosaur left no score on the head" ;;
    success:*) report failure "Sedosaur scored the head ${SCORE}/5, not 5/5" ;;
    *) report failure "the Sedosaur review of the head ended ${CONCLUSION}" ;;
esac

# A review/bot pull request has auto-merge on before anyone reviews it, so a request in
# the body of an approval could merge before the agent answers it. A pull request the
# agent gate skips, such as one labeled agent/needs-human, is left to a person.
GATE=$("$HERE/agent_gate.sh" "$PR" shepherd -)
if [ "$GATE" = run ]; then
    BODIES=$("$HERE/review_bodies.sh" "$PR" | jq -s length)
    if [ "$BODIES" -gt 0 ]; then
        report pending "waiting for agent answers to review bodies: ${BODIES} \
(agent/needs-human skips)"
    fi
fi
report success "Sedosaur scored the head 5/5"
