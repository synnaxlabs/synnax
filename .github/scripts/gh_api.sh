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
# In GitHub Actions it also prints a line to stderr with the count of REST requests of
# the job so far and the rate limit headers of the last response, such as "gh-rest:
# job=3 remaining=14210 used=790". The count of the job is kept in RUNNER_TEMP. A call
# with --paginate counts as one request and gives no headers, since gh prints a header
# block for each page among the body lines. A GraphQL call is not counted, since it
# uses a separate budget.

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
raw=$(mktemp)
trap 'rm -f "$out" "$err" "$raw"' EXIT

COUNT=false
INCLUDE=false
if [ "${GITHUB_ACTIONS:-}" = true ]; then
    COUNT=true
    INCLUDE=true
    for arg in "$@"; do
        case "$arg" in
            --paginate) INCLUDE=false ;;
            graphql) COUNT=false INCLUDE=false ;;
        esac
    done
fi
requests=0
limits=""

# Moves the header block that --include prints before the body out of the output.
strip_headers() {
    awk -v meta="$raw.meta" '
        NR == 1 && /^HTTP\/[0-9.]+ [0-9][0-9][0-9]/ { in_head = 1; n++; next }
        in_head {
            if ($0 == "\r" || $0 == "") { in_head = 0; next }
            line = tolower($0)
            sub(/\r$/, "", line)
            if (line ~ /^x-ratelimit-remaining: /) left = substr(line, 24)
            if (line ~ /^x-ratelimit-used: /) used = substr(line, 19)
            next
        }
        { print }
        END { printf "%d remaining=%s used=%s\n", n, left, used > meta }
    ' "$raw" > "$out"
    local n rest
    read -r n rest < "$raw.meta"
    rm -f "$raw.meta"
    requests=$((requests + n))
    if ((n > 0)); then
        limits=$rest
    fi
}

for ((attempt = 1; ; attempt++)); do
    code=0
    if [ "$INCLUDE" = true ]; then
        gh api "$@" --include > "$raw" 2> "$err" || code=$?
        strip_headers
    else
        gh api "$@" > "$out" 2> "$err" || code=$?
        if [ "$COUNT" = true ]; then
            requests=$((requests + 1))
        fi
    fi
    if ((code == 0 || attempt == ATTEMPTS)) \
        || ! grep -qE "$TRANSIENT" "$err"; then
        break
    fi
    echo "gh api: transient failure, retry $attempt in ${delay}s" >&2
    sleep "$delay"
    delay=$((delay * 2))
done

if [ "$COUNT" = true ]; then
    total=$requests
    if [ -n "${RUNNER_TEMP:-}" ]; then
        echo "$requests" >> "$RUNNER_TEMP/gh_rest_calls"
        total=$(awk '{ n += $1 } END { print n }' "$RUNNER_TEMP/gh_rest_calls")
    fi
    echo "gh-rest: job=$total ${limits:-remaining= used=}" >&2
fi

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
