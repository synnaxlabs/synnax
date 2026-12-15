#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Packs and installs the client with pack_ts.sh, and checks that the syntax of each
# packed Synnax package runs in the minimum browsers and that each package exports its
# package.json. Then it runs smoke.mjs in Node.js (current, 22.20.0, and 24.5.0), Deno,
# Bun, Chromium, Firefox, and WebKit, and loads the client with require() in each
# Node.js version. The test writes channels and projects to the Core at
# SYNNAX_TEST_HOST and SYNNAX_TEST_PORT (default localhost:9090). When
# SYNNAX_TEST_CA_CERT_FILE names a CA certificate, the test also runs in each Node.js
# version, Deno, and Bun against the TLS Core at SYNNAX_TEST_TLS_PORT (default 9091)
# that the CA signs.

set -euo pipefail

smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

"$repo/scripts/pack_ts.sh" client "$work"
cd "$work"
browsers=$(cd "$repo/configs/eslint" && node --input-type=module --eval '
import { BROWSERS } from "@synnaxlabs/eslint-config/browsers";
console.log(BROWSERS);
')
echo "Checking the syntax for $browsers"
pnpm --dir "$repo" exec es-check checkBrowser --module --browserslistQuery="$browsers" \
    "$work/node_modules/@synnaxlabs/*/dist/**/*.js"
echo "Reading the package.json of each packed Synnax package"
node --eval '
for (const name of require("node:fs").readdirSync("node_modules/@synnaxlabs"))
    console.log(require(`@synnaxlabs/${name}/package.json`).name);
'
cp "$smoke/smoke.mjs" "$smoke/index.html" "$smoke/importmap.html" \
    "$smoke/worker.mjs" "$smoke/worker.html" .
require='require("@synnaxlabs/client")'
echo "Node.js $(node --version)"
node smoke.mjs
node --eval "$require"
# The workspace tooling needs a newer Node.js, so only this test covers the floor of
# each line.
floors=(22.20.0 24.5.0)
for floor in "${floors[@]}"; do
    echo "Node.js $floor"
    pnpm --package="node@runtime:$floor" dlx node smoke.mjs
    pnpm --package="node@runtime:$floor" dlx node --eval "$require"
done
deno --version | head -1
# Immer reads NODE_ENV when it loads.
allow_env=NODE_ENV,SYNNAX_TEST_HOST,SYNNAX_TEST_PORT,SYNNAX_TEST_SECURE
allow_env+=,SYNNAX_TEST_CA_CERT
deno run --allow-net --allow-env="$allow_env" smoke.mjs
echo "Bun $(bun --version)"
bun smoke.mjs
if [ -n "${SYNNAX_TEST_CA_CERT_FILE:-}" ]; then
    echo "TLS"
    tls=(SYNNAX_TEST_PORT="${SYNNAX_TEST_TLS_PORT:-9091}" SYNNAX_TEST_SECURE=true)
    ca=$(cat "$SYNNAX_TEST_CA_CERT_FILE")
    env "${tls[@]}" SYNNAX_TEST_CA_CERT="$ca" node smoke.mjs
    for floor in "${floors[@]}"; do
        echo "Node.js $floor"
        env "${tls[@]}" SYNNAX_TEST_CA_CERT="$ca" \
            pnpm --package="node@runtime:$floor" dlx node smoke.mjs
    done
    # A Deno WebSocket cannot trust a caCert, so Deno takes the CA with --cert.
    env "${tls[@]}" deno run --allow-net --allow-env="$allow_env" \
        --cert "$SYNNAX_TEST_CA_CERT_FILE" smoke.mjs
    env "${tls[@]}" SYNNAX_TEST_CA_CERT="$ca" bun smoke.mjs
else
    echo "Skipping the TLS runs: SYNNAX_TEST_CA_CERT_FILE is not set"
fi
node "$smoke/browser.mjs" "$work"
