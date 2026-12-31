#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs a download command, and runs it again after 10 and 30 seconds when it fails. Only
# for a command with no retry of its own that is safe to repeat. For `gh release
# download`, pass --clobber, since a cut download leaves its file.
# Usage: retry.sh <command> [<argument>...]

set -uo pipefail

if [ "$#" -eq 0 ]; then
    echo "usage: retry.sh <command> [<argument>...]" >&2
    exit 2
fi

for wait in 10 30 0; do
    code=0
    "$@" || code=$?
    if [ "$code" = 0 ] || [ "$wait" = 0 ]; then exit "$code"; fi
    echo "::warning::$1 failed with exit code $code, retrying in ${wait}s" >&2
    sleep "$wait"
done
