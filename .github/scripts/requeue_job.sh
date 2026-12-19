#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Finds the agent or Sedosaur jobs of a run that Agent - Requeue runs again. Usage:
# requeue_job.sh <run> <conclusion>, where <conclusion> is the conclusion of the run.
# Prints "<job id> TAB <drained> TAB <job name>" for each such job, or nothing. drained
# is what made the seat leave the pool: limit, token, or false. GitHub runs one job
# again, or every failed and cancelled job. So when another job failed or was cancelled,
# this prints only the first job. The relay job does not count: it cancels its own run.
#
# agent.yaml runs a drain step only when the agent stopped at a usage limit or a
# rejected token. A runner that the drain stopped just after it took a job leaves no
# such step, only a lost runner on a seat that shut down. An idle seat never shuts down
# under a job, so such a job of a failed run runs again too, as does a job whose runner
# service restarted under it. A runner that goes away after GitHub gave it a job, but
# before it took the job, leaves the job cancelled with no runner name. A person or
# concurrency cancels with other text, so only that annotation counts. In a cancelled
# run, such a job prints only after a job that the drain step stopped. A seat that
# `seat.sh register` boots has no login until the fleet controller starts it, so a job
# that failed to read the login of its seat runs again too. Environment: GH_TOKEN and
# GITHUB_REPOSITORY.

set -euo pipefail

RUN=${1:?usage: requeue_job.sh <run> <conclusion>}
CONCLUSION=${2:?usage: requeue_job.sh <run> <conclusion>}
REPO=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
LOG=$(mktemp)
trap 'rm -f "$LOG"' EXIT

JOBS="repos/$REPO/actions/runs/$RUN/jobs?filter=latest"
jobs=$("$(dirname "$0")/gh_api.sh" --paginate "$JOBS" --jq '
  .jobs[]
  | select(.conclusion | IN("success", "skipped", "neutral", null) | not)
  | select(.name | startswith("Relay the failure") | not)
  | [((.conclusion == "failure"
        or (.conclusion == "cancelled" and (.runner_name // "") == ""))
      and (.name | test("(^|/ )(Run \\([a-z]+\\)|Review|Judge the rebuttals)$"))),
      .id, (.runner_name // "" | if . == "" then "-" else . end),
      (first(.steps[] | select(.conclusion == "success") | .name
        | select(startswith("Leave the pool until"))
        | if endswith("resets") then "limit" else "token" end) // false),
      any(.steps[]; .name == "Read the Claude login" and .conclusion == "failure"),
      .name] | @tsv')

found=""
lost=""
failed=0
stopped=0
while IFS=$'\t' read -r agent id runner drained loginless name; do
    [ -n "$id" ] || continue
    failed=$((failed + 1))
    [ "$agent" = true ] || continue
    if [ "$drained" = false ]; then
        [ "$CONCLUSION" = failure ] || [ "$runner" = - ] || continue
        [ "$runner" = - ] || [[ $runner == host-*-*-r* ]] || continue
        if [ "$loginless" = false ]; then
            notes="repos/$REPO/check-runs/$id/annotations"
            messages=$("$(dirname "$0")/gh_api.sh" "$notes" --jq '.[].message')
            if [ "$runner" = - ]; then
                grep -qF 'was not acquired by Runner' <<< "$messages" || continue
            elif ! grep -qE 'shutdown signal|lost communication' <<< "$messages"; then
                # A runner service that restarts under its job annotates only "The
                # operation was canceled." Its log tells why.
                log="repos/$REPO/actions/jobs/$id/logs"
                gh api --allow-escape-sequences "$log" > "$LOG" \
                    || echo "::warning::Could not read the log of job $id." >&2
                shutdown='^[^ ]+ ##\[error\]The runner has received a shutdown signal'
                grep -qE "$shutdown" "$LOG" || continue
            fi
        fi
    fi
    stopped=$((stopped + 1))
    line="$id"$'\t'"$drained"$'\t'"$name"$'\n'
    if [ "$drained" = false ] && [ "$CONCLUSION" != failure ]; then
        lost+=$line
    else
        found+=$line
    fi
done <<< "$jobs"
if [ -n "$found" ]; then found+=$lost; fi
if [ "$stopped" -lt "$failed" ]; then found=${found%%$'\n'*}; fi
if [ -n "$found" ]; then printf '%s\n' "${found%$'\n'}"; fi
