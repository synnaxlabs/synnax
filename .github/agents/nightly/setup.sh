#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Gives a nightly agent the tools its rules ask for: the pnpm and uv workspaces, the
# Playwright browsers, and a Core of this revision at localhost:9090 for the client
# tests. The Core keeps its data in memory, logs to $RUNNER_TEMP/core.log, and stops
# with the job.
#
# Environment: RUNNER_TEMP (required), SYNNAX_LICENSE_KEY (optional).

set -euo pipefail

: "${RUNNER_TEMP:?RUNNER_TEMP must name a directory for the Core}"
cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

pnpm install --frozen-lockfile
uv sync --all-packages --frozen
pnpm install-browsers:client --with-deps
(cd core && go build -o "$RUNNER_TEMP/synnax" .)

nohup "$RUNNER_TEMP/synnax" start -i -m -l localhost:9090 \
    > "$RUNNER_TEMP/core.log" 2>&1 &
for _ in $(seq 60); do
    if curl -fsS -X POST http://localhost:9090/api/v1/connectivity/check \
        -H "Content-Type: application/json" -d '{}' > /dev/null 2>&1; then
        echo "Core: localhost:9090, log: $RUNNER_TEMP/core.log"
        exit 0
    fi
    sleep 1
done
tail -n 50 "$RUNNER_TEMP/core.log" >&2
echo "The Core did not start" >&2
exit 1
