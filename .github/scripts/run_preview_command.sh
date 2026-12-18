#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs COMMAND on the preview host INSTANCE through the SSM document DOCUMENT, prints
# its output, and exits non-zero when the command fails or does not end in WAIT_SECONDS.
# The default of 2100 is the stale time of preview.sh (1500) plus 600 for the longest
# deploy, so CI still waits for a deploy that starts just before it goes stale.
# DOCUMENT defaults to synnax-preview, which runs only the preview commands CI sends.
# The host runs one deploy at a time, so a command can wait behind a burst of deploys.

set -euo pipefail

: "${COMMAND:?}" "${INSTANCE:?}"
wait=${WAIT_SECONDS:-2100}

id=$(aws ssm send-command --instance-ids "$INSTANCE" \
    --document-name "${DOCUMENT:-synnax-preview}" \
    --parameters "$(jq -nc --arg c "$COMMAND" '{commands: [$c]}')" \
    --timeout-seconds "$wait" --query Command.CommandId --output text)

start=$SECONDS
last=
while :; do
    sleep 5
    # SSM reports no invocation for a moment after the send. The detail Delayed means the
    # SSM agent on the host was full, and SSM sends the command again after a backoff.
    state=$(aws ssm get-command-invocation --command-id "$id" \
        --instance-id "$INSTANCE" --query '[Status, StatusDetails]' --output text \
        2> /dev/null || echo Pending)
    status=${state%%$'\t'*}
    elapsed=$((SECONDS - start))
    if [[ $state != "$last" ]]; then echo "${state//$'\t'/: } after $elapsed s"; fi
    last=$state
    case "$status" in
        Pending | InProgress | Delayed) ((elapsed < wait)) || break ;;
        *) break ;;
    esac
done

aws ssm get-command-invocation --command-id "$id" --instance-id "$INSTANCE" \
    --query '[StandardOutputContent, StandardErrorContent]' --output text
echo "Status: $status"
[[ $status == Success ]]
