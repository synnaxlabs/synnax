#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Prints the work a pull request needs before it is done, one item per line, and nothing
# when it is done. Usage: shepherd_work.sh <pr>. The items are "conflict", "ci <run id>
# <attempt>" for a failed CI run on the head that no unfinished Agent - Rerun run will
# rerun, "codeql <path>:<line> <rule> <message>" for each open alert that blocks a merge
# when the CodeQL check or the CodeQL gate failed, "queue [<run id>]" for a merge queue
# removal after the head commit, with the failed merge group run when found,
# "queue-gate" for such a removal when only the Review gate of the merge group failed,
# "threads <count>" for review threads that need action, "review <id> <changed> <url>"
# for each review body that needs action, with the time of its last change, and
# "outside-diff" for open Sedosaur findings outside the diff. Reviews count only from
# people with write access and Sedosaur.

set -euo pipefail

PR=${1:?usage: shepherd_work.sh <pr>}
REPO=${GITHUB_REPOSITORY:-synnaxlabs/synnax}
HERE=$(dirname "$0")
GH_API="$HERE/gh_api.sh"

# GitHub computes the mergeable state on the first read after a change.
for _ in 1 2 3; do
    PULL=$("$GH_API" "repos/${REPO}/pulls/${PR}" \
        --jq '"\(.head.sha) \(.mergeable_state) \(.base.ref)"')
    read -r SHA STATE BASE <<< "$PULL"
    [ "$STATE" = unknown ] || break
    sleep "${SHEPHERD_RETRY_SECONDS:-5}"
done
if [ "$STATE" = dirty ]; then
    echo conflict
fi

# Agent - Rerun waits for the CI run to end, then reruns it, so an unfinished one leaves
# no CI work. This read comes before the CI run: a rerun that lands between the two then
# shows as a new attempt.
RERUNS=$("$GH_API" "repos/${REPO}/actions/workflows/agent.rerun.yaml/runs?per_page=100" \
    --jq '.workflow_runs[] | select(.status != "completed") | .display_title')

RUNS="repos/${REPO}/actions/workflows/ci.yaml/runs"
QUERY="head_sha=${SHA}&event=pull_request&per_page=1"
read -r RUN ATTEMPT CONCLUSION < <("$GH_API" "${RUNS}?${QUERY}" \
    --jq '.workflow_runs[0] | "\(.id) \(.run_attempt) \(.conclusion)"')
# CI wakes the shepherd from inside the run, once its OK job fails.
if [ "$RUN" != null ] && [ "$CONCLUSION" = null ]; then
    CONCLUSION=$("$GH_API" "repos/${REPO}/actions/runs/${RUN}/jobs?per_page=100" \
        --paginate --jq '.jobs[] | select(.name == "OK") | .conclusion')
fi
if [ "$CONCLUSION" = failure ] \
    && ! grep -qxF "Rerun CI run ${RUN} of #${PR}" <<< "$RERUNS"; then
    echo "ci $RUN $ATTEMPT"
fi

# The CodeQL check fails on new alerts at the failure threshold of the repository, which
# matches the main ruleset. The alert list comes from the last finished analysis, so it
# waits for the head's scan, and it can hold alerts the pull request did not add.
SCANS="repos/${REPO}/actions/workflows/codeql.yaml/runs?${QUERY}"
CHECKS="repos/${REPO}/commits/${SHA}/check-runs?check_name=CodeQL"
if [ "$("$GH_API" "$SCANS" --jq '.workflow_runs[0].status')" = completed ] \
    && [ "$("$GH_API" "$CHECKS" --jq '.check_runs[0].conclusion')" = failure ]; then
    ALERTS="code-scanning/alerts?ref=refs/pull/${PR}/merge&state=open&per_page=100"
    # The main ruleset blocks security alerts of medium or higher and other errors.
    # shellcheck disable=SC2016 # The jq program uses jq variables.
    "$GH_API" "repos/${REPO}/${ALERTS}" --paginate --jq '.[]
        | select(.rule | if .security_severity_level != null
            then .security_severity_level | IN("medium", "high", "critical")
            else .severity == "error" end)
        | .most_recent_instance as $at
        | "codeql \($at.location.path):\($at.location.start_line) \(.rule.id)"
            + " \($at.message.text | gsub("\\s+"; " "))"'
fi

# The CodeQL gate fails on alerts open on the merge ref and not on the base, also on
# lines the pull request did not change. GitHub keeps only 10 of its annotations, so
# this repeats its comparison against the last analyzed merge commit.
GATE="repos/${REPO}/commits/${SHA}/check-runs?check_name=CodeQL%20gate"
if [ "$("$GH_API" "$GATE" --jq '.check_runs[0].conclusion')" = failure ]; then
    MERGE_REF="refs/pull/${PR}/merge"
    ANALYSES="code-scanning/analyses?ref=${MERGE_REF}&tool_name=CodeQL&per_page=1"
    MERGE=$("$GH_API" "repos/${REPO}/${ANALYSES}" --jq '.[0].commit_sha')
    python3 "$HERE/codeql_new_alerts.py" --work "$MERGE_REF" "refs/heads/${BASE}" \
        "$MERGE"
fi

# The span from the head commit to a later merge queue removal for failed checks that
# no new enqueue followed. A removal by a bot counts too: pull_unmergeable.py removes a
# failed entry before the queue does.
# shellcheck disable=SC2016 # The GraphQL query uses GraphQL variables.
SPAN=$("$GH_API" graphql -F p="$PR" -f o="${REPO%/*}" -f r="${REPO#*/}" -f query='
query($o: String!, $r: String!, $p: Int!) {
  repository(owner: $o, name: $r) {
    pullRequest(number: $p) {
      commits(last: 1) { nodes { commit { committedDate } } }
      timelineItems(
        last: 1
        itemTypes: [ADDED_TO_MERGE_QUEUE_EVENT, REMOVED_FROM_MERGE_QUEUE_EVENT]
      ) {
        nodes {
          ... on RemovedFromMergeQueueEvent {
            createdAt
            reason
            actor { __typename }
          }
        }
      }
    }
  }
}' --jq '.data.repository.pullRequest
    | .commits.nodes[0].commit.committedDate as $head
    | .timelineItems.nodes[0] as $removal
    | select(($removal.reason == "failed_checks" or ($removal.reason == "manual"
        and $removal.actor.__typename == "Bot")) and $removal.createdAt > $head)
    | "\($head)..\($removal.createdAt)"')
# The removal cancels the runs of its merge group, so a failed run can end cancelled.
# When no run of the newest group failed and its Review gate failed, the pull request
# needs only its gate judged again, and no change of code. An older group can hold an
# earlier removal, so only the newest counts, also for the failed run it names.
if [ -n "$SPAN" ]; then
    GROUPS_API="repos/${REPO}/actions/runs?event=merge_group&created=${SPAN}"
    # The API lists the newest run first.
    GROUP_RUNS=$("$GH_API" "$GROUPS_API" --paginate --jq ".workflow_runs[]
            | select(.head_branch | test(\"^gh-readonly-queue/.+/pr-${PR}-\"))
            | \"\(.conclusion) \(.id) \(.head_sha)\"")
    read -r _ _ NEWEST _ <<< "$GROUP_RUNS"
    NEWEST_RUNS=$(awk -v sha="$NEWEST" 'NF && $3 == sha' <<< "$GROUP_RUNS")
    GROUP=$(grep -m1 '^failure ' <<< "$NEWEST_RUNS" || true)
    GATE=
    if [ -z "$GROUP" ]; then
        GROUP=$(grep -m1 '^cancelled ' <<< "$NEWEST_RUNS" || true)
    fi
    if [ -n "$NEWEST" ] && ! grep -q '^failure ' <<< "$NEWEST_RUNS"; then
        GATE=$("$GH_API" "repos/${REPO}/commits/${NEWEST}/status" --jq '.statuses[]
            | select(.context == "Review gate" and .state == "failure") | .state')
    fi
    if [ -n "$GATE" ]; then
        echo queue-gate
    else
        read -r _ GROUP _ <<< "$GROUP"
        echo "queue${GROUP:+ ${GROUP}}"
    fi
fi

THREADS=$("$HERE/review_threads.sh" "$PR" | wc -l | tr -d ' ')
if [ "$THREADS" -gt 0 ]; then
    echo "threads $THREADS"
fi

# The agent runs on the pull request branch, which can predate review_bodies.sh, so
# each line names the review for it.
"$HERE/review_bodies.sh" "$PR" | jq -r '"review \(.id) \(.changed) \(.url)"'

OUTSIDE=$("$HERE/outside_diff.sh" "$PR")
if [ -n "$OUTSIDE" ]; then
    echo outside-diff
fi
