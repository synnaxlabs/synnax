#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

set -euo pipefail

echo "Starting Synnax server..."

# Create the data directory, with the secrets folder of the embedded Driver
secrets_dir="$HOME/synnax-data/secrets"
mkdir -p "$secrets_dir"

# Start Synnax in background
log="$HOME/synnax-data/synnax-core.log"
cd $HOME/synnax-data
$HOME/synnax-binaries/synnax start -mi --secrets-dir "$secrets_dir" \
    --password synnax-test-password > "$log" 2>&1 &
pid=$!

fail() {
    echo "ERROR: $1"
    echo "Core log ($log):"
    tail -n 200 "$log" || true
    exit 1
}

# The Core opens its port before the embedded Driver starts, and it exits when the
# Driver misses its start timeout. Only the ready line shows a finished start. The
# deadline stays under the step's timeout, so the log prints before the kill.
echo "Waiting for server startup..."
deadline=$((SECONDS + 45))
until grep -q "Synnax is running and available at" "$log" 2> /dev/null; do
    if ! kill -0 "$pid" 2> /dev/null; then
        wait "$pid" && code=0 || code=$?
        fail "Synnax exited during startup with code $code"
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
        fail "Synnax did not start within 45 seconds"
    fi
    sleep 1
done

echo "Synnax server started successfully and is ready!"

# Output Synnax version
$HOME/synnax-binaries/synnax version
