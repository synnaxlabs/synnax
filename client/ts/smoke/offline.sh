#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Packs and installs the client with pack_ts.sh, then runs offline.mjs in Node.js
# 22.20.0 and 24.5.0, Deno, and Bun, each with a new temporary home folder. The test
# needs no Core, so it runs on each OS, Git Bash on Windows included.

set -euo pipefail

smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

"$repo/scripts/pack_ts.sh" client "$work"
cd "$work"
cp "$smoke/offline.mjs" .

# Runs the command with a new home folder. The runtimes on Windows take native paths.
run() {
    local home
    home=$(mktemp -d "$work/home.XXXXXX")
    if command -v cygpath > /dev/null; then home=$(cygpath -w "$home"); fi
    env HOME="$home" USERPROFILE="$home" LOCALAPPDATA="$home\\AppData\\Local" \
        SMOKE_HOME="$home" XDG_CONFIG_HOME= "$@"
}

# pnpm keeps its store in the home folder, so the test runs each Node.js binary itself.
for floor in 22.20.0 24.5.0; do
    echo "Node.js $floor"
    node=$(pnpm --package="node@runtime:$floor" dlx node --print process.execPath)
    run "$node" offline.mjs
done
deno --version | head -1
run deno run --allow-all offline.mjs
echo "Bun $(bun --version)"
run bun offline.mjs
