// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";

/** A package export entry as written in `package.json`. */
export interface ExportEntry {
  types: string;
  default: string;
}

/** The module names of a package: every `src/<name>/index.ts`, sorted. */
export const discoverModules = (root: string): string[] =>
  readdirSync(path.join(root, "src"), { withFileTypes: true })
    .filter(
      (entry) =>
        entry.isDirectory() &&
        existsSync(path.join(root, "src", entry.name, "index.ts")),
    )
    .map((entry) => entry.name)
    .sort();

/**
 * The `exports` map a subpath-only package must carry for the given modules, plus a
 * passthrough for static files under `dist/`, and under `static/` when `assets` is
 * true.
 */
export const moduleExports = (
  modules: string[],
  assets: boolean = false,
): Record<string, ExportEntry | string> => ({
  ...Object.fromEntries(
    modules.map((name) => [
      `./${name}`,
      { types: `./dist/${name}/index.d.ts`, default: `./dist/${name}/index.js` },
    ]),
  ),
  "./dist/*": "./dist/*",
  ...(assets ? { "./static/*": "./static/*" } : {}),
});

/** The `exports` map the package at `root` must carry. */
export const packageExports = (root: string): Record<string, ExportEntry | string> =>
  moduleExports(discoverModules(root), existsSync(path.join(root, "static")));

/**
 * The `publishConfig.exports` map for a package with the given `exports`: every entry
 * except the test utilities under `./testutil`, which need Vitest and never publish.
 */
export const publishedExports = <V>(exports: Record<string, V>): Record<string, V> =>
  Object.fromEntries(
    Object.entries(exports).filter(
      ([key]) => key !== "./testutil" && !key.startsWith("./testutil/"),
    ),
  );

/**
 * Throws when the package's `package.json` exports differ from `expected`, which
 * `source` describes, or when its `publishConfig.exports` is not
 * {@link publishedExports} of them. The message names the script that regenerates
 * them.
 */
export const checkExports = (
  root: string,
  expected: Record<string, unknown>,
  source: string,
): void => {
  const manifest = JSON.parse(readFileSync(path.join(root, "package.json"), "utf8"));
  const published = manifest.publishConfig?.exports;
  if (
    JSON.stringify(manifest.exports ?? {}) === JSON.stringify(expected) &&
    (published == null ||
      JSON.stringify(published) === JSON.stringify(publishedExports(expected)))
  )
    return;
  throw new Error(
    `package.json exports do not match ${source}. Run \`pnpm exports\` in ${root}.`,
  );
};
