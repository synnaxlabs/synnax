#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Usage: electron.sh [version...]
#
# Packs and installs the client with pack_ts.sh, then runs electron.mjs in each Electron
# version (default: the floor, 39.0.0). The test needs no Core. On Linux without a
# display, it runs Electron under xvfb-run.

set -euo pipefail

# 39.0.0 is the first Electron major that bundles Node.js 22.20 or later in each
# release.
versions=("${@:-39.0.0}")
smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
# Electron gets its own project, since the trust policy of the client's project rejects
# a dependency of Electron.
bin=$(mktemp -d)
trap 'rm -rf "$work" "$bin"' EXIT

"$repo/scripts/pack_ts.sh" client "$work"
cd "$work"
cp "$smoke/electron.mjs" "$smoke/electron.html" "$smoke/unreachable.mjs" \
    "$smoke/renderer.mjs" .
"$repo/client/ts/node_modules/.bin/esbuild" renderer.mjs --bundle --format=iife \
    --global-name=smoke --platform=browser --outfile=electron-renderer.js \
    --log-level=error
run() {
    if [ "$(uname)" = Linux ] && [ -z "${DISPLAY:-}" ]; then
        xvfb-run --auto-servernum "$@"
    else
        "$@"
    fi
}
for version in "${versions[@]}"; do
    # The script that downloads the binary unzips only part of it in Node.js 26 on
    # Linux, and exits with success, so it runs in Node.js 24.
    pnpm --dir "$bin" add --ignore-scripts "electron@$version" --reporter=silent
    # It does not retry its download from GitHub.
    for wait in 10 30 0; do
        pnpm --package=node@runtime:24.5.0 dlx node \
            "$bin/node_modules/electron/install.js" && break
        [ "$wait" = 0 ] && exit 1
        sleep "$wait"
    done
    # A CI runner cannot start the Chromium sandbox.
    run timeout 120 "$bin/node_modules/.bin/electron" --no-sandbox electron.mjs
done
