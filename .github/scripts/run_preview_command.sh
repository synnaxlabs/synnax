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
# its output, and exits non-zero when the command fails or does not end in 25 minutes.
# DOCUMENT defaults to synnax-preview, which runs only the preview commands CI sends.
# The host runs one deploy at a time, so a command can wait behind a burst of deploys.

set -euo pipefail

: "${COMMAND:?}" "${INSTANCE:?}"

id=$(aws ssm send-command --instance-ids "$INSTANCE" \
    --document-name "${DOCUMENT:-synnax-preview}" \
    --parameters "$(jq -nc --arg c "$COMMAND" '{commands: [$c]}')" \
    --timeout-seconds 1500 --query Command.CommandId --output text)

last=
for i in $(seq 300); do
    sleep 5
    # SSM reports no invocation for a moment after the send. The detail Delayed means the
    # SSM agent on the host was full, and SSM sends the command again after a backoff.
    state=$(aws ssm get-command-invocation --command-id "$id" \
        --instance-id "$INSTANCE" --query '[Status, StatusDetails]' --output text \
        2> /dev/null || echo Pending)
    status=${state%%$'\t'*}
    if [[ $state != "$last" ]]; then echo "${state//$'\t'/: } after $((i * 5)) s"; fi
    last=$state
    case "$status" in
        Pending | InProgress | Delayed) continue ;;
        *) break ;;
    esac
done

aws ssm get-command-invocation --command-id "$id" --instance-id "$INSTANCE" \
    --query '[StandardOutputContent, StandardErrorContent]' --output text
echo "Status: $status"
[[ $status == Success ]]
