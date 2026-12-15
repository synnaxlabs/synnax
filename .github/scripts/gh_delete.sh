#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Deletes a GitHub resource. It passes when the resource is already gone (HTTP 404). It
# reads the HTTP status, because GitHub can answer an error with an empty body, and gh
# then prints no status. It retries an HTTP 5xx, or a request that got no response. Any
# other failure exits at once with the response.
# GH_API_RETRY_DELAY sets the seconds before the first retry; it doubles after that.
# Usage: gh_delete.sh <api path>
# Environment: GH_TOKEN.

set -uo pipefail

API_PATH=${1:?usage: gh_delete.sh <api path>}
ATTEMPTS=5
delay=${GH_API_RETRY_DELAY:-2}

for ((attempt = 1; ; attempt++)); do
    if response=$(gh api "$API_PATH" -X DELETE --include 2>&1); then
        exit 0
    fi
    status=$(awk '/^HTTP\/[0-9.]+ [0-9]/ { print $2; exit }' <<< "$response")
    result=${status:+HTTP }${status:-no response}
    case "$status" in
        404) exit 0 ;;
        5?? | "") ;;
        *) break ;;
    esac
    if ((attempt == ATTEMPTS)); then
        break
    fi
    echo "DELETE $API_PATH: $result, retry $attempt in ${delay}s" >&2
    sleep "$delay"
    delay=$((delay * 2))
done

echo "$response" >&2
echo "::error::DELETE $API_PATH failed: $result" >&2
exit 1
