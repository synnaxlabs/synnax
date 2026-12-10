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
# or success, and head is the commit it judged. A pull request needs one tier label and
# a Sedosaur 5/5 of the head. A pull request Dependabot opened and wrote every commit of
# passes without a review. A fork also needs a signed contributor license agreement and
# a maintainer's approval of the head. Exits non-zero only when the GitHub API fails.

# shellcheck disable=SC2016 # The GraphQL queries and jq programs use their variables.
set -euo pipefail

PR=${1:?usage: check_review.sh <pr_number>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
GH_API="$(dirname "$0")/gh_api.sh"

report() {
    printf '%s\t%s\t%s\n' "$1" "$2" "$HEAD"
    exit 0
}

# One GraphQL query reads the pull request and the Sedosaur reviews of its last commit,
# which is almost always the head. The GraphQL limit is apart from the REST limit.
RUNS='checkSuites(first: 100, filterBy: {checkName: "Sedosaur Review"}) { nodes {
    app { slug }
    checkRuns(first: 100, filterBy: {checkName: "Sedosaur Review", checkType: ALL}) {
        nodes { externalId startedAt conclusion title } } } }'
PULL_QUERY='query($owner: String!, $name: String!, $pr: Int!) {
    repository(owner: $owner, name: $name) { pullRequest(number: $pr) {
        headRefOid baseRefName isCrossRepository
        author { __typename login }
        labels(first: 100) { nodes { name } }
        commits(last: 1) { nodes { commit { oid '"$RUNS"' } } } } } }'
HEAD_QUERY='query($owner: String!, $name: String!, $oid: GitObjectID!) {
    repository(owner: $owner, name: $name) {
        object(oid: $oid) { ... on Commit { '"$RUNS"' } } } }'
# Prints "<conclusion> <score>" of the newest Sedosaur review of this pull request and
# base. Only the Sedosaur app can write its check runs, so the score is its own.
REVIEW='def review($key): [.checkSuites.nodes[] | select(.app.slug == "sedosaur")
    | .checkRuns.nodes[] | select(.externalId == $key)]
    | max_by(.startedAt) // {}
    | "\((.conclusion // "none") | ascii_downcase) \(.title // ""
        | capture("^Confidence Score: (?<n>[0-9])/5$").n // "none")";'
export PR
OWNER=${REPO%%/*}
NAME=${REPO#*/}
PULL=$("$GH_API" graphql -f query="$PULL_QUERY" -f owner="$OWNER" -f name="$NAME" \
    -F pr="$PR" --jq "$REVIEW"' .data.repository.pullRequest
        | (env.PR + ":" + .baseRefName) as $key
        | (.commits.nodes[0].commit // {}) as $last
        | "\(.headRefOid) \(.baseRefName) \(.isCrossRepository) \(
            (.author.login // "ghost") + (if .author.__typename == "Bot"
            then "[bot]" else "" end)) \(
            [.labels.nodes[].name | select(startswith("review/"))] | join(","))",
        if $last.oid == .headRefOid then $last | review($key)
        else "unknown unknown" end')
read -r HEAD BASE FORK AUTHOR TIER <<< "${PULL%%$'\n'*}"
LAST_REVIEW=${PULL#*$'\n'}

# Git author emails are free to set, so a commit counts as Dependabot's only when GitHub
# also signed and committed it.
if [ "$AUTHOR" = "dependabot[bot]" ]; then
    OTHERS=$("$GH_API" "repos/${REPO}/pulls/${PR}/commits?per_page=100" --paginate \
        --jq '.[] | select(.author.login != "dependabot[bot]"
            or .committer.login != "web-flow"
            or .commit.verification.verified != true) | .sha')
    if [ -z "$OTHERS" ]; then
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
    APPROVED=$("$(dirname "$0")/fork_approved.sh" "$PR" "$HEAD")
    if [ "$APPROVED" != true ]; then
        report pending "waiting for a maintainer to approve the head"
    fi
fi

# Only a review of the head counts. A push after the review starts a new one. When the
# push leaves the diff the same, it gets the last review at once, and changes of the
# base outside the diff are left to CI. The newest review of this pull request and base
# decides, since a commit can head two pull requests and a rerun must not be shadowed by
# an earlier success.
export KEY="${PR}:${BASE}"
if [ "$LAST_REVIEW" = "unknown unknown" ]; then
    LAST_REVIEW=$("$GH_API" graphql -f query="$HEAD_QUERY" -f owner="$OWNER" \
        -f name="$NAME" -f oid="$HEAD" --jq "$REVIEW"' .data.repository.object | review(env.KEY)')
fi
read -r CONCLUSION SCORE <<< "$LAST_REVIEW"
case "$CONCLUSION:$SCORE" in
    none:*) report pending "waiting for the Sedosaur review of the head" ;;
    success:5) report success "Sedosaur scored the head 5/5" ;;
    success:none) report failure "Sedosaur left no score on the head" ;;
    success:*) report failure "Sedosaur scored the head ${SCORE}/5, not 5/5" ;;
    *) report failure "the Sedosaur review of the head ended ${CONCLUSION}" ;;
esac
