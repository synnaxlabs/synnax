// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Serves the consumer project at argv[2] and loads six pages in Chromium, Firefox, and
// WebKit: a Vite, an esbuild, a webpack, and a Rollup bundle, importmap.html, which
// loads the packed files with no bundler, and worker.html, which runs an esbuild bundle
// in a dedicated web worker.

import { copyFile, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, join } from "node:path";

import { nodeResolve } from "@rollup/plugin-node-resolve";
import replace from "@rollup/plugin-replace";
import { build as esbuild } from "esbuild";
import { chromium, firefox, webkit } from "playwright";
import { rollup } from "rollup";
import { build } from "vite";
import webpack from "webpack";

const root = process.argv[2];

// An import map reads no package exports, so it names each module subpath of X.
const X = "node_modules/@synnaxlabs/x";
const { exports } = JSON.parse(await readFile(join(root, X, "package.json"), "utf8"));
const subpaths = Object.entries(exports)
  .filter(([key, entry]) => key !== "." && typeof entry === "object")
  .map(
    ([key, entry]) =>
      `"@synnaxlabs/x/${key.slice(2)}": "./${X}/${entry.default.slice(2)}"`,
  );
const importMap = join(root, "importmap.html");
const page = await readFile(importMap, "utf8");
await writeFile(
  importMap,
  page.replace('"imports": {', `"imports": {${subpaths.join(",")},`),
);
await build({ root, base: "./", logLevel: "error" });
await esbuild({
  entryPoints: [join(root, "smoke.mjs")],
  bundle: true,
  format: "esm",
  outfile: join(root, "esbuild", "smoke.mjs"),
  logLevel: "error",
});
await esbuild({
  entryPoints: [join(root, "worker.mjs")],
  bundle: true,
  format: "esm",
  outfile: join(root, "worker", "worker.mjs"),
  logLevel: "error",
});
// Without the browser option, node-resolve ignores the browser field of Freighter and
// bundles Undici. Immer reads process.env.NODE_ENV, which a browser does not have.
const bundle = await rollup({
  input: join(root, "smoke.mjs"),
  plugins: [
    nodeResolve({ browser: true }),
    replace({
      preventAssignment: true,
      "process.env.NODE_ENV": JSON.stringify("production"),
    }),
  ],
  // Zod has circular imports and comments that Rollup reads as bad annotations.
  onwarn: (warning, warn) => {
    if (!["CIRCULAR_DEPENDENCY", "INVALID_ANNOTATION"].includes(warning.code))
      warn(warning);
  },
});
const { output } = await bundle.write({
  dir: join(root, "rollup"),
  format: "es",
  entryFileNames: "[name].mjs",
});
const undici = output.flatMap((chunk) =>
  Object.keys(chunk.modules ?? {}).filter((id) => id.includes("/undici/")),
);
if (undici.length > 0) throw new Error(`Rollup bundled Undici: ${undici[0]}`);
const stats = await new Promise((resolve, reject) =>
  webpack(
    {
      mode: "production",
      target: "web",
      context: root,
      entry: "./smoke.mjs",
      output: { path: join(root, "webpack"), filename: "smoke.mjs", module: true },
      experiments: { outputModule: true },
      performance: { hints: false },
    },
    (err, stats) => (err == null ? resolve(stats) : reject(err)),
  ),
);
if (stats.hasErrors()) throw new Error(stats.toString("errors-only"));
for (const bundler of ["esbuild", "webpack", "rollup"])
  await copyFile(join(root, "index.html"), join(root, bundler, "index.html"));
await copyFile(join(root, "worker.html"), join(root, "worker", "index.html"));

const TYPES = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".mjs": "text/javascript",
};
const server = createServer((req, res) => {
  const path = join(root, new URL(req.url, "http://localhost").pathname);
  readFile(path).then(
    (body) => {
      res.writeHead(200, { "Content-Type": TYPES[extname(path)] ?? "text/plain" });
      res.end(body);
    },
    () => res.writeHead(404).end(),
  );
});
await new Promise((resolve) => server.listen(0, "localhost", resolve));
const origin = `http://localhost:${server.address().port}`;
const env = {
  SYNNAX_TEST_HOST: process.env.SYNNAX_TEST_HOST,
  SYNNAX_TEST_PORT: process.env.SYNNAX_TEST_PORT,
};

try {
  for (const type of [chromium, firefox, webkit]) {
    const browser = await type.launch();
    try {
      const pages = [
        "dist/index.html",
        "esbuild/index.html",
        "webpack/index.html",
        "rollup/index.html",
        "importmap.html",
        "worker/index.html",
      ];
      for (const page of pages) {
        const tab = await browser.newPage();
        await tab.addInitScript((env) => (globalThis.smokeEnv = env), env);
        const failed = new Promise((_, reject) => {
          tab.on("pageerror", reject);
          tab.on("response", (res) => {
            if (res.request().resourceType() === "script" && !res.ok())
              reject(new Error(`${res.status()} ${res.url()}`));
          });
        });
        await tab.goto(`${origin}/${page}`);
        await Promise.race([tab.waitForFunction(() => globalThis.smoked), failed]);
        console.log(`${type.name()} ${page}: ok`);
      }
    } finally {
      await browser.close();
    }
  }
} finally {
  server.close();
}
