#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Usage: check_declarations_ts.sh <package> <directory>
#        check_declarations_ts.sh --window
#
# Type-checks the declaration files of each entry point of @synnaxlabs/<package>,
# installed in <directory> by pack_ts.sh, as a strict consumer with skipLibCheck off
# sees them. It checks a browser consumer with the bundler and nodenext module
# resolutions, and a Node.js consumer without the DOM lib, each with every supported
# TypeScript minor. With --window, it only fails if those minors are not the ones less
# than two years old.

set -euo pipefail

# The newest patch of each TypeScript minor less than two years old, oldest first. When
# the oldest changes, measure the budget in client/ts/smoke/size.mjs again with it.
versions=(5.8.3 5.9.3 6.0.3 7.0.2)

if [ "${1:-}" = --window ]; then
    # The window of a minor starts at its first stable release.
    curl -fsS https://registry.npmjs.org/typescript | node -e '
const minor = (v) => v.replace(/\.\d+$/, "");
const tested = process.argv.slice(1).map(minor);
const time = JSON.parse(require("fs").readFileSync(0)).time;
const start = new Date();
start.setUTCFullYear(start.getUTCFullYear() - 2);
const released = {};
for (const [v, date] of Object.entries(time)) {
  if (!/^\d+\.\d+\.\d+$/.test(v)) continue;
  const at = new Date(date);
  if (!(released[minor(v)] <= at)) released[minor(v)] = at;
}
const supported = Object.keys(released).filter((m) => released[m] >= start);
const missing = supported.filter((m) => !tested.includes(m));
const stale = tested.filter((m) => !supported.includes(m));
for (const m of missing) console.error(`TypeScript ${m} is supported: add it to versions`);
for (const m of stale)
  console.error(`TypeScript ${m} is past the two-year window: remove it from versions`);
if (missing.length + stale.length > 0) process.exit(1);
' "${versions[@]}"
    exit
fi

package=$1
work=$(cd "$2" && pwd)

manifest=$work/node_modules/@synnaxlabs/$package/package.json

# The Node.js types of the oldest Node.js line that the package supports.
node=$(node -p 'require(process.argv[1]).engines.node.match(/\d+/)[0]' "$manifest")
# The Node.js 22 types need an old major of undici-types that predates provenance on
# the package, as with the excludes in the repo's pnpm-workspace.yaml.
grep -q '^trustPolicyExclude:' "$work/pnpm-workspace.yaml" \
    || printf 'trustPolicyExclude:\n  - "undici-types@6.21.0"\n' >> "$work/pnpm-workspace.yaml"
# size.mjs reads the oldest TypeScript under its own name.
compilers=("typescript@${versions[0]}")
for version in "${versions[@]}"; do
    compilers+=("typescript-$version@npm:typescript@$version")
done
pnpm --dir "$work" add --reporter=silent "${compilers[@]}" "@types/node@$node"

# Wildcard exports such as ./dist/* and the ./package.json export name files, not entry
# points.
node -e '
const [manifest, name] = process.argv.slice(1);
Object.keys(require(manifest).exports)
  .filter((key) => !key.includes("*") && !key.endsWith(".json"))
  .forEach((key, i) =>
    console.log("export * as e" + i + " from " + JSON.stringify(name + key.slice(1))),
  );
' "$manifest" "@synnaxlabs/$package" > "$work/index.ts"
for consumer in "bundler browser" "nodenext browser" "nodenext node"; do
    read -r resolution runtime <<< "$consumer"
    module=$([ "$resolution" = bundler ] && echo esnext || echo nodenext)
    if [ "$runtime" = browser ]; then
        lib='"ES2024", "DOM"'
        types=''
    else
        lib='"ES2024"'
        types='"node"'
    fi
    cat > "$work/tsconfig.json" << EOF
{
  "compilerOptions": {
    "strict": true,
    "skipLibCheck": false,
    "noEmit": true,
    "target": "ES2024",
    "lib": [$lib],
    "types": [$types],
    "module": "$module",
    "moduleResolution": "$resolution"
  },
  "files": ["index.ts"]
}
EOF
    for version in "${versions[@]}"; do
        echo "Checking @synnaxlabs/$package, $resolution, $runtime, TypeScript $version"
        node "$work/node_modules/typescript-$version/bin/tsc" \
            --project "$work/tsconfig.json"
    done
done
