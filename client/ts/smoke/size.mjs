// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Measures the client that pack_ts.sh installed in the project at argv[2], and fails if
// a measure passes its budget. It bundles the Synnax class for a browser, minified and
// gzipped. Then it type-checks a minimal consumer of the Synnax class with skipLibCheck
// off, with the TypeScript that check_declarations_ts.sh installed in the project.

import { execFileSync } from "node:child_process";
import { mkdirSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

import { build } from "esbuild";

// The bundle budget is about 16% above the bundle on 2026-12-17: a maintainer chose
// more headroom than 10% so that small changes do not pass it one after another. The
// declaration budget is about 10% above the cost on 2026-12-14. Raise a budget again
// only for growth that is worth it.
const BUNDLE_BUDGET = 300_000;
const DECLARATION_BYTES_BUDGET = 3_800_000;
// The memory that the consumer check uses, in KB. The value is for CONSUMER_TYPESCRIPT.
// It is about 10% above the cost on 2026-12-28, as the declaration budget was.
const CHECK_MEMORY_BUDGET = 850_000;
const CONSUMER_TYPESCRIPT = "5.8.3";

const work = process.argv[2];
const pkg = join(work, "node_modules", "@synnaxlabs", "client");
let failed = false;
const report = (name, value, budget, unit) => {
  const over = budget != null && value > budget;
  const limit = budget == null ? "" : `, budget ${budget}`;
  console.log(`@synnaxlabs/client ${name}: ${[value, unit].join(" ").trim()}${limit}`);
  if (!over) return;
  console.error(`The ${name} is over the budget`);
  failed = true;
};

const { outputFiles } = await build({
  stdin: {
    contents: 'export { Synnax } from "@synnaxlabs/client";',
    resolveDir: work,
  },
  bundle: true,
  minify: true,
  format: "esm",
  platform: "browser",
  write: false,
  logLevel: "error",
});
report(
  "browser bundle",
  gzipSync(outputFiles[0].contents).length,
  BUNDLE_BUDGET,
  "B gz",
);

let files = 0;
let bytes = 0;
let declarationBytes = 0;
for (const entry of readdirSync(pkg, { recursive: true, withFileTypes: true })) {
  if (!entry.isFile()) continue;
  const size = statSync(join(entry.parentPath, entry.name)).size;
  files++;
  bytes += size;
  if (entry.name.endsWith(".d.ts")) declarationBytes += size;
}
report("packed archive", statSync(join(work, "client.tgz")).size, null, "B");
report("unpacked package", bytes, null, `B in ${files} files`);
report("declarations", declarationBytes, DECLARATION_BYTES_BUDGET, "B");

const require = createRequire(join(work, "package.json"));
const { version } = require("typescript/package.json");
if (version !== CONSUMER_TYPESCRIPT) {
  console.error(
    `The project has TypeScript ${version}, but the memory budget is for ` +
      `${CONSUMER_TYPESCRIPT}: measure again and move CONSUMER_TYPESCRIPT`,
  );
  process.exit(1);
}
const consumer = join(work, "size");
mkdirSync(consumer, { recursive: true });
writeFileSync(
  join(consumer, "index.ts"),
  'export { Synnax } from "@synnaxlabs/client";\n',
);
writeFileSync(
  join(consumer, "tsconfig.json"),
  JSON.stringify({
    compilerOptions: {
      strict: true,
      skipLibCheck: false,
      noEmit: true,
      target: "ES2024",
      lib: ["ES2024", "DOM"],
      types: [],
      module: "esnext",
      moduleResolution: "bundler",
    },
    files: ["index.ts"],
  }),
);
// The heap limit lets the check pass the budget and report it, not stop with no heap.
// With --expose-gc, tsc collects garbage before it reads the memory, so the measure is
// the memory that the check keeps.
const diagnostics = execFileSync(
  process.execPath,
  [
    "--max-old-space-size=8192",
    "--expose-gc",
    require.resolve("typescript/lib/tsc.js"),
    "--project",
    consumer,
    "--extendedDiagnostics",
  ],
  { encoding: "utf8" },
);
const diagnostic = (name) => {
  const match = diagnostics.match(new RegExp(`^${name}:\\s+([\\d.]+)`, "m"));
  if (match == null) throw new Error(`tsc printed no ${name}`);
  return Number(match[1]);
};
console.log(`Consumer check, TypeScript ${version}, skipLibCheck off`);
report("consumer check memory", diagnostic("Memory used"), CHECK_MEMORY_BUDGET, "KB");
report("consumer check files", diagnostic("Files"), null, "");
report("consumer check types", diagnostic("Types"), null, "");
report("consumer check time", diagnostic("Total time"), null, "s");
if (failed) process.exit(1);
