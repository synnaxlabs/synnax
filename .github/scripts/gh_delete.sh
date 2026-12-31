#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Deletes a GitHub resource. It passes when the resource is already gone (HTTP 404),
# such as after a failed delete that landed. It retries and fails as gh_api.sh does.
# Usage: gh_delete.sh <api path>
# Environment: GH_TOKEN.

set -uo pipefail

API_PATH=${1:?usage: gh_delete.sh <api path>}

code=0
output=$("$(dirname "$0")/gh_api.sh" "$API_PATH" -X DELETE 2>&1) || code=$?
if ((code != 0)) && grep -qE '\(HTTP 404\)$' <<< "$output"; then
    echo "$API_PATH is already gone"
    exit 0
fi
if [ -n "$output" ]; then
    echo "$output" >&2
fi
exit "$code"
