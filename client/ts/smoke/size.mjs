// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Bundles the Synnax class from the client that pack_ts.sh installed in the project at
// argv[2] for a browser, minified, and fails if the gzipped bundle passes the budget.

import { gzipSync } from "node:zlib";

import { build } from "esbuild";

// About 10% above the size on 2026-12-08. Raise it only for growth that is worth it.
const BUDGET = 280_000;

const { outputFiles } = await build({
  stdin: {
    contents: 'export { Synnax } from "@synnaxlabs/client";',
    resolveDir: process.argv[2],
  },
  bundle: true,
  minify: true,
  format: "esm",
  platform: "browser",
  write: false,
  logLevel: "error",
});
const size = gzipSync(outputFiles[0].contents).length;
console.log(
  `@synnaxlabs/client browser bundle: ${size} bytes gzipped, budget ${BUDGET}`,
);
if (size > BUDGET) {
  console.error("The bundle is over the budget");
  process.exit(1);
}
