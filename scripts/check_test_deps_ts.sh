#!/bin/bash

# Copyright 2026 Synnax Labs, Inc.
#
# Use of this software is governed by the Business Source License included in the file
# licenses/BSL.txt.
#
# As of the Change Date specified in that file, in accordance with the Business Source
# License, use of this software will be governed by the Apache License, Version 2.0,
# included in the file licenses/APL.txt.

# Usage: check_test_deps_ts.sh <directory>
#
# Fails when a Synnax package that pack_ts.sh installed in <directory> lists Vitest as a
# dependency of any kind, or holds a file that imports it. npm checks optional peers
# strictly, so a Vitest peer breaks the install in a project with another Vitest major.

set -euo pipefail

work=$(cd "$1" && pwd)

node - "$work/node_modules/@synnaxlabs" << 'EOF_NODE'
const fs = require("node:fs");
const path = require("node:path");

const FIELDS = [
  "dependencies",
  "peerDependencies",
  "optionalDependencies",
  "peerDependenciesMeta",
];
const IMPORT = /(?:from\s*|import\s*\(?\s*|require\s*\(\s*)["']vitest(?:\/[^"']*)?["']/;
const root = process.argv[2];
const problems = [];
const walk = (dir) => {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name !== "node_modules") walk(full);
    } else if (/\.(c|m)?[jt]sx?$/.test(entry.name) && IMPORT.test(fs.readFileSync(full, "utf8")))
      problems.push(`${path.relative(root, full)} imports vitest`);
  }
};
for (const name of fs.readdirSync(root)) {
  const dir = path.join(root, name);
  const manifest = JSON.parse(fs.readFileSync(path.join(dir, "package.json"), "utf8"));
  for (const field of FIELDS)
    if (manifest[field] != null && "vitest" in manifest[field])
      problems.push(`@synnaxlabs/${name} lists vitest in ${field}`);
  walk(dir);
}
if (problems.length > 0) {
  console.error(problems.join("\n"));
  process.exit(1);
}
console.log(`No packed Synnax package needs vitest: ${fs.readdirSync(root).join(", ")}`);
EOF_NODE
