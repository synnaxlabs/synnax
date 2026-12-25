#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Sends a signed file to Apple for notarization, and waits until Apple accepts it.
#
# Usage: notarize.sh <file>
#
# The file is a zip archive, a disk image, or an installer package.
#
# Required environment variables:
#   APPLE_ID       - Apple ID that submits the file
#   APPLE_PASSWORD - App-specific password of the Apple ID
#   APPLE_TEAM_ID  - Developer team of the Apple ID
set -euo pipefail

: "${APPLE_ID:?APPLE_ID is required}"
: "${APPLE_PASSWORD:?APPLE_PASSWORD is required}"
: "${APPLE_TEAM_ID:?APPLE_TEAM_ID is required}"

FILE=${1:?usage: notarize.sh <file>}

NOTARY=(--apple-id "$APPLE_ID" --password "$APPLE_PASSWORD"
    --team-id "$APPLE_TEAM_ID" --output-format json)
# The budget covers the uploads and the polls, and leaves the step limit room to
# report the last status.
BUDGET=$((40 * 60))
START=$(date +%s)
# An upload to the Apple notary service fails at times, so a failed one is sent again.
for ATTEMPT in 1 2 3; do
    echo "Notarization upload attempt $ATTEMPT of 3"
    if SUBMISSION=$(xcrun notarytool submit "$FILE" "${NOTARY[@]}"); then
        break
    fi
    if [ "$ATTEMPT" = 3 ]; then
        echo "Notarization upload failed after 3 attempts" >&2
        exit 1
    fi
    sleep 10
done
ID=$(jq -r .id <<< "$SUBMISSION")
# A second upload would start again at the end of the queue, so the script polls the
# same submission until the budget ends. A poll that fails, such as on a timeout or a
# 401, is tried again.
STATUS=""
while :; do
    if INFO=$(xcrun notarytool info "$ID" "${NOTARY[@]}"); then
        NEXT=$(jq -r .status <<< "$INFO")
        [ "$NEXT" = "$STATUS" ] || echo "Notarization status: $NEXT"
        STATUS=$NEXT
    else
        echo "Notarization status poll failed: $INFO"
    fi
    [ -z "$STATUS" ] || [ "$STATUS" = "In Progress" ] || break
    [ $(($(date +%s) - START)) -lt "$BUDGET" ] || break
    sleep 30
done
MINUTES=$((($(date +%s) - START) / 60))
case "$STATUS" in
    Accepted) ;;
    "")
        echo "Got no status for submission $ID in $MINUTES min" >&2
        exit 1
        ;;
    "In Progress")
        echo "Submission $ID still In Progress after $MINUTES min" >&2
        exit 1
        ;;
    *)
        xcrun notarytool log "$ID" "${NOTARY[@]}" || true
        echo "Apple marked submission $ID $STATUS" >&2
        exit 1
        ;;
esac
