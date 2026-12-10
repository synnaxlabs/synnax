#!/usr/bin/env bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Runs `gh api` with the given arguments. It retries a transient failure: an empty, cut,
# or plain text body, an HTTP 5xx, a GraphQL timeout or internal error, or a network
# error, such as a reset HTTP/2 stream.
# Every other failure, such as a 404 or 422, exits at once with gh's output and exit
# code. A transient failure that outlasts the retries exits with 75 (EX_TEMPFAIL), so a
# caller can tell it from a real error. A failed write can still land, so only send
# requests that are safe to repeat.
# GH_API_RETRY_DELAY sets the seconds before the first retry; it doubles after that. The
# default waits 30 seconds in all, which is longer than a short GitHub fault.

set -uo pipefail

ATTEMPTS=5
TRANSIENT='unexpected end of JSON input|invalid character|HTTP 5[0-9]{2}([^0-9]|$)'
TRANSIENT+='|dial tcp|connection reset|i/o timeout|TLS handshake timeout|unexpected EOF'
TRANSIENT+='|stream error: stream ID|error connecting to'
TRANSIENT+='|Something went wrong while executing your query'
TRANSIENT+="|couldn't respond to your request in time"

delay=${GH_API_RETRY_DELAY:-2}
out=$(mktemp)
err=$(mktemp)
trap 'rm -f "$out" "$err"' EXIT

for ((attempt = 1; ; attempt++)); do
    code=0
    gh api "$@" > "$out" 2> "$err" || code=$?
    if ((code == 0 || attempt == ATTEMPTS)) \
        || ! grep -qE "$TRANSIENT" "$err"; then
        break
    fi
    echo "gh api: transient failure, retry $attempt in ${delay}s" >&2
    sleep "$delay"
    delay=$((delay * 2))
done

# gh prints the body of a failed call to stdout. It goes to stderr, so a caller that
# writes stdout to a file, such as GITHUB_OUTPUT, gets nothing.
if ((code == 0)); then
    cat "$out"
else
    cat "$out" >&2
fi
cat "$err" >&2
if ((code != 0)) && grep -qE "$TRANSIENT" "$err"; then
    exit 75
fi
exit "$code"
