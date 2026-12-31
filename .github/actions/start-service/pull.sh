#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Logs Docker in to GitHub Container Registry with TOKEN and pulls IMAGE. The registry
# drops logins and pulls at times, and can report a part of an image as not found for
# minutes. A failed try runs again after each wait, in seconds. Exits with 1 when the
# last try fails.
# Usage: pull.sh [<wait>...]

set -uo pipefail

for wait in "$@" ""; do
    if docker login ghcr.io --username "$GITHUB_ACTOR" --password-stdin <<< "$TOKEN" \
        && docker pull --quiet "$IMAGE"; then
        exit 0
    fi
    if [ -n "$wait" ]; then sleep "$wait"; fi
done
exit 1
