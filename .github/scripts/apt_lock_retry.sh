#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs a command that runs apt-get, and runs it again while it fails on the lock of the
# package lists or of the package cache, for up to 10 minutes. apt-get never waits for
# these two locks, so a job fails at once when apt-daily or another job on the host
# holds one. Any other failure ends the script with the status of the command.
# Usage: apt_lock_retry.sh COMMAND...

set -euo pipefail

log=$(mktemp)
trap 'rm -f "$log"' EXIT
for attempt in {1..60}; do
    status=0
    "$@" 2>&1 | tee "$log" || status=${PIPESTATUS[0]}
    if ((status == 0)) || ! grep -Eq \
        'Could not get lock /var/(lib/apt/lists|cache/apt/archives)/lock' "$log"; then
        exit "$status"
    fi
    if ((attempt < 60)); then
        echo "An apt lock is held. Trying again in 10 s."
        sleep 10
    fi
done
echo "::error::An apt lock stayed held for 10 minutes."
exit "$status"
