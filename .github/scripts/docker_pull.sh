#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs `docker pull --quiet` with the given arguments, such as an image and a platform.
# A transient failure runs again up to five times in all, with a wait that doubles from
# 10 seconds and a jitter. Public registries, such as ECR Public, limit the pulls of
# each IP address, and hosted runners share addresses, so a pull can get
# "toomanyrequests". Any other failure, such as an unknown manifest, exits at once.
# Usage: docker_pull.sh [docker pull options] <image>

set -uo pipefail

if [ "$#" -eq 0 ]; then
    echo "usage: docker_pull.sh [docker pull options] <image>" >&2
    exit 2
fi

ATTEMPTS=5
transient='toomanyrequests|rate exceeded|too many requests|status: (429|5[0-9]{2})'
transient+='|HTTP (429|5[0-9]{2})|timeout|timed out|deadline exceeded'
transient+='|connection reset|connection refused|unexpected EOF|no such host'

delay=10
for attempt in $(seq "$ATTEMPTS"); do
    if output=$(docker pull --quiet "$@" 2>&1); then
        echo "$output"
        exit 0
    fi
    echo "$output" >&2
    if ! grep -Eiq "$transient" <<< "$output"; then
        exit 1
    fi
    if [ "$attempt" -eq "$ATTEMPTS" ]; then
        echo "::error::docker pull $* still failing after $ATTEMPTS attempts" >&2
        exit 1
    fi
    # Jitter keeps the jobs of one run from retrying in step.
    wait_seconds=$((delay + RANDOM % (delay / 2 + 1)))
    echo "::warning::docker pull $* failed, retrying in ${wait_seconds}s" >&2
    sleep "$wait_seconds"
    delay=$((delay * 2))
done
