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

KILLED_PROCESSES=false

echo "Checking for existing synnax processes..."
# Exclude this script from the search (script path contains "synnax")
SYNNAX_PIDS=$(pgrep -f "synnax" 2> /dev/null | grep -v "^$$\$" | grep -v "^$PPID\$" || true)
# Also filter out any processes that are running this kill script
SYNNAX_PIDS=$(echo "$SYNNAX_PIDS" | while read pid; do
    if [ -n "$pid" ] && ! grep -q "kill_synnax" <<< "$(ps -p "$pid" -o args= 2> /dev/null)"; then
        echo "$pid"
    fi
done)

if [ -n "$SYNNAX_PIDS" ]; then
    echo "Found synnax processes, killing them..."
    echo "$SYNNAX_PIDS" | xargs -r kill 2> /dev/null || true
    sleep 2
    echo "$SYNNAX_PIDS" | xargs -r kill -9 2> /dev/null || true
    echo "Synnax processes killed"
    KILLED_PROCESSES=true
else
    echo "No synnax processes found"
fi

# Wait for processes to fully terminate before cleanup
if [ "$KILLED_PROCESSES" = true ]; then
    echo "Waiting 10 seconds for processes to fully terminate..."
    sleep 10
fi

echo "Checking for Docker containers using port 9090..."
DOCKER_CONTAINERS=$(docker ps -q --filter "publish=9090" 2> /dev/null || true)
if [ -n "$DOCKER_CONTAINERS" ]; then
    echo "Found Docker containers using port 9090, killing them..."
    echo "$DOCKER_CONTAINERS" | xargs -r docker kill 2> /dev/null || true
    echo "$DOCKER_CONTAINERS" | xargs -r docker rm -f 2> /dev/null || true
    echo "Docker containers killed"
    KILLED_PROCESSES=true
else
    echo "No Docker containers found using port 9090"
fi

echo "Cleaning up synnax directories..."
[ -d "$HOME/synnax-binaries" ] && rm -rf "$HOME/synnax-binaries" && echo "Removed synnax-binaries directory from $HOME" || echo "No synnax-binaries directory found in $HOME"
[ -d "$HOME/synnax-data" ] && rm -rf "$HOME/synnax-data" && echo "Removed synnax-data directory from $HOME" || echo "No synnax-data directory found in $HOME"

# A force-killed Core never removes its cache workdir (UserCacheDir/synnax), so one
# orphaned dir per run leaks here. Clear it to stop unbounded disk growth.
SYNNAX_CACHE_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/synnax"
if [ -d "$SYNNAX_CACHE_DIR" ]; then
    rm -rf "$SYNNAX_CACHE_DIR"
    echo "Removed synnax cache directory: $SYNNAX_CACHE_DIR"
else
    echo "No synnax cache directory found at $SYNNAX_CACHE_DIR"
fi

# Check if directories still exist after cleanup
echo "Verifying directory cleanup..."
if [ -d "$HOME/synnax-binaries" ] || [ -d "$HOME/synnax-data" ]; then
    echo "❌ ERROR: synnax directories still exist after cleanup:"
    [ -d "$HOME/synnax-binaries" ] && echo "  - $HOME/synnax-binaries still exists"
    [ -d "$HOME/synnax-data" ] && echo "  - $HOME/synnax-data still exists"
    echo "Directory cleanup failed"
    exit 1
else
    echo "✅ Directory cleanup verified - no synnax directories found"
fi

echo "Synnax process cleanup completed"
exit 0
