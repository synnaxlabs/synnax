#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Logs Docker in to a registry with the password or token in TOKEN. A registry sometimes
# drops the connection or does not answer, so a failed login runs again, up to five
# attempts in total. A password that Docker Hub rejects fails at once. GitHub Container
# Registry gives a wrong token and a fault the same answer, so that login uses all of
# its attempts.
# Usage: registry_login.sh <registry> <username>

set -euo pipefail

if [ "$#" -ne 2 ] || [ -z "$1" ]; then
    echo "usage: registry_login.sh <registry> <username>" >&2
    exit 2
fi
registry=$1
username=$2
if [ -z "$username" ] || [ -z "${TOKEN:-}" ]; then
    echo "::error::The login to $registry has no username or no TOKEN."
    exit 2
fi

attempts=5
for ((attempt = 1; attempt <= attempts; attempt++)); do
    if output=$(docker login "$registry" --username "$username" --password-stdin \
        <<< "$TOKEN" 2>&1); then
        echo "Logged in to $registry"
        exit 0
    fi
    echo "$output" >&2
    if [[ $output == *"incorrect username or password"* ]]; then
        echo "::error::$registry rejected the username or password."
        exit 1
    fi
    if ((attempt < attempts)); then
        sleep $((attempt * 10))
    fi
done
echo "::error::Could not log in to $registry after $attempts attempts."
exit 1
