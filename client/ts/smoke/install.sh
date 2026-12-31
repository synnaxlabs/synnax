#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Installs the packed client with npm, Yarn with Plug'n'Play in strict mode, and Bun,
# and runs install.mjs, which needs no Core, from each install.

set -euo pipefail

npm=12.2.3
yarn=4.19.0
smoke=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$smoke/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

"$repo/scripts/pack_ts.sh" client "$work/pack"

# Each project depends on the packed client and Freighter, which install.mjs imports,
# points the other Synnax packages at their tarballs, and pins the other dependencies to
# the versions in the workspace lockfile.
lockfile_pins=$(node -p '
    Object.entries(require(process.argv[1]))
        .map(([name, version]) => `"${name}": "${version}",`)
        .join("")
' "$work/pack/pins.json")
project() {
    local dir="$work/$1" field=$2 deps="" pins=$lockfile_pins tgz name
    mkdir "$dir"
    cp "$smoke/install.mjs" "$smoke/unreachable.mjs" "$dir"
    for tgz in "$work"/pack/*.tgz; do
        name=$(basename "$tgz" .tgz)
        case $name in
            client | freighter) deps+="\"@synnaxlabs/$name\": \"file:$tgz\"," ;;
        esac
        pins+="\"@synnaxlabs/$name\": \"file:$tgz\","
    done
    cat > "$dir/package.json" << JSON
{
  "type": "module",
  "dependencies": { ${deps%,} },
  "$field": { ${pins%,} }
}
JSON
    cd "$dir"
}

echo "npm $npm"
project npm overrides
# npm checks optional peers strictly, so a Vitest peer of another major fails here.
pnpm --reporter=silent --package="npm@$npm" dlx npm install --no-audit --no-fund \
    --loglevel=error vitest@4
node install.mjs "npm, Node.js"

echo "Yarn $yarn"
project yarn resolutions
cat > .yarnrc.yml << YAML
nodeLinker: pnp
pnpMode: strict
enableGlobalCache: false
enableTelemetry: false
YAML
yarn=(pnpm --reporter=silent --package="@yarnpkg/cli-dist@$yarn" dlx yarn)
YARN_ENABLE_IMMUTABLE_INSTALLS=false "${yarn[@]}" install --mode=skip-build
"${yarn[@]}" node install.mjs "Yarn, Node.js"

echo "Bun $(bun --version)"
project bun overrides
bun install --silent
node install.mjs "Bun, Node.js"
bun install.mjs "Bun, Bun"
