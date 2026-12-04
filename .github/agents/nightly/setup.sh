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
# Playwright browsers, and a Core of this revision for the client tests. An agent host
# runs several jobs at once, so each job's Core takes its own free port, which the job
# reads from SYNNAX_TEST_PORT. The Core keeps its data in memory, logs to
# $RUNNER_TEMP/core.log, and stops with the job.
#
# Environment: RUNNER_TEMP and GITHUB_ENV (required), SYNNAX_LICENSE_KEY (optional).

set -euo pipefail

: "${RUNNER_TEMP:?RUNNER_TEMP must name a directory for the Core}"
: "${GITHUB_ENV:?GITHUB_ENV must name the file of the job variables}"
cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

pnpm install --frozen-lockfile
uv sync --all-packages --frozen
# The jobs of a host share apt and the browser cache of the runner user.
flock /tmp/nightly-agent-browsers.lock pnpm install-browsers:client --with-deps
(cd core && go build -o "$RUNNER_TEMP/synnax" .)

port=$(python3 -c 'import socket; s = socket.socket(); s.bind(("localhost", 0))
print(s.getsockname()[1])')
nohup "$RUNNER_TEMP/synnax" start -i -m -l "localhost:$port" \
    > "$RUNNER_TEMP/core.log" 2>&1 &
pid=$!
# Another process can take the port first. Setup then fails: it accepts only a port
# that this job's Core listens on.
for _ in $(seq 60); do
    kill -0 "$pid" 2> /dev/null || break
    if [[ $(ss -Hltnp "sport = :$port") == *"pid=$pid,"* ]] \
        && curl -fsS -X POST "http://localhost:$port/api/v1/connectivity/check" \
            -H "Content-Type: application/json" -d '{}' > /dev/null 2>&1; then
        echo "SYNNAX_TEST_PORT=$port" >> "$GITHUB_ENV"
        echo "Core: localhost:$port, log: $RUNNER_TEMP/core.log"
        exit 0
    fi
    sleep 1
done
tail -n 50 "$RUNNER_TEMP/core.log" >&2
echo "The Core did not start on port $port" >&2
exit 1
