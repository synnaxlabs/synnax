// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference types="vitest/config" />

import { lib, testCore } from "@synnaxlabs/vite-plugin";
import { playwright } from "@vitest/browser-playwright";
import { globSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";
import type { TestProjectInlineConfiguration } from "vitest/config";

import packageJSON from "./package.json" with { type: "json" };

// Specs that check that the test Core comes from the provided `synnaxTestCore`.
const PROVIDED_CORE_SPECS = "src/**/*.provided.spec.ts";

// Spec files that need a Node API, so only the Node project runs them.
const NODE_SPECS = [
  // Set the Cookie header, which a browser forbids.
  "src/auth/auth.cookie.spec.ts",
  // Start HTTP, HTTPS, or WebSocket servers, or use the file system.
  "src/client.spec.ts",
  "src/env/env.spec.ts",
  "src/framer/streamer.spec.ts",
  "src/transport/transport.spec.ts",
  // Reach the Core through a TCP proxy.
  "src/channel/builtinLine.spec.ts",
  "src/channel/builtins.spec.ts",
  "src/channel/channel.spec.ts",
  "src/connection/downtime.spec.ts",
  "src/schematic/lateFrames.spec.ts",
  "src/task/task.spec.ts",
  "src/testutil/client.spec.ts",
  "src/transport/keepAlive.spec.ts",
  // Listen for unhandled rejections on `process`.
  "src/framer/cache/streamer/streamer.spec.ts",
  // Read the filter vectors from the file system.
  "src/**/where.spec.ts",
  // Reads the frame codec vectors from the file system.
  "src/framer/codec/codec.spec.ts",
  // Reads the orphan vectors from the file system.
  "src/schematic/orphans.spec.ts",
  // Reads the path vectors from the file system.
  "src/channel/paths.vectors.spec.ts",
  // Finds a closed port with a TCP server.
  "src/impact/unreachable.spec.ts",
];

// A stale entry would let a browser run a Node spec.
for (const spec of NODE_SPECS)
  if (globSync(spec, { cwd: import.meta.dirname }).length === 0)
    throw new Error(`${spec} in NODE_SPECS matches no file`);

/**
 * @returns a project that runs the specs in one browser. Browsers run one after
 * another, after the Node projects, so two runs of a spec never share the Core at once.
 */
const browserProject = (
  browser: "chromium" | "firefox" | "webkit",
  groupOrder: number,
): TestProjectInlineConfiguration => ({
  extends: true,
  test: {
    name: browser,
    setupFiles: ["src/testutil/browser.ts"],
    include: ["src/**/*.spec.ts"],
    exclude: [PROVIDED_CORE_SPECS, ...NODE_SPECS],
    benchmark: { include: [] },
    sequence: { groupOrder },
    browser: {
      enabled: true,
      headless: true,
      provider: playwright(),
      instances: [{ browser }],
    },
  },
});

// Immer's own builds read `process.env.NODE_ENV` at load, which Deno refuses without
// --allow-env and a browser with no bundler does not have. The client ships Immer's
// production build instead, and its modules import that copy.
const vendorImmer = (): Plugin => ({
  name: "vendor-immer",
  apply: "build",
  closeBundle: {
    order: "post",
    sequential: true,
    handler: () => {
      const outDir = path.resolve(import.meta.dirname, "dist");
      const immer = path.dirname(
        createRequire(import.meta.url).resolve("immer/package.json"),
      );
      const vendored = path.join(outDir, "immer.js");
      const license = readFileSync(path.join(immer, "LICENSE"), "utf8").trim();
      const code = readFileSync(path.join(immer, "dist/immer.production.mjs"), "utf8");
      writeFileSync(
        vendored,
        `/*\n${license}\n*/\n${code.replace(/\n\/\/# sourceMappingURL=.*\s*$/, "\n")}`,
      );
      for (const file of globSync("**/*.js", { cwd: outDir })) {
        const full = path.join(outDir, file);
        if (full === vendored) continue;
        let src = readFileSync(full, "utf8");
        if (src.includes('from "immer"')) {
          let rel = path
            .relative(path.dirname(full), vendored)
            .replaceAll(path.sep, "/");
          if (!rel.startsWith(".")) rel = `./${rel}`;
          src = src.replaceAll('from "immer"', `from "${rel}"`);
          writeFileSync(full, src);
        }
        if (/["']immer(\/[^"']*)?["']/.test(src))
          throw new Error(
            `dist/${file} still imports immer in a form vendor-immer does not rewrite`,
          );
      }
    },
  },
});

export default defineConfig({
  define: { __VERSION__: JSON.stringify(packageJSON.version) },
  plugins: [lib({ name: "client", transpiled: true }), vendorImmer()],
  test: {
    globals: true,
    provide: testCore(),
    testTimeout: 15_000,
    expect: { poll: { timeout: 5000 } },
    projects: [
      {
        extends: true,
        test: {
          name: "client",
          setupFiles: ["src/testutil/setup.ts"],
          exclude: ["**/node_modules/**", "**/dist/**", PROVIDED_CORE_SPECS],
        },
      },
      {
        extends: true,
        test: {
          name: "provided-core",
          setupFiles: ["src/testutil/setup.ts"],
          include: [PROVIDED_CORE_SPECS],
          benchmark: { include: [] },
          provide: { synnaxTestCore: { host: "provided", port: 1 } },
        },
      },
      // V8 coverage reads only Chromium, so `cov` leaves out WebKit and Firefox.
      browserProject("chromium", 1),
      browserProject("webkit", 2),
      browserProject("firefox", 3),
    ],
    coverage: {
      include: ["src/**/*.ts", "src/**/*.tsx"],
      exclude: [
        "src/**/*.spec.ts",
        "src/**/*.spec.tsx",
        "src/**/*.bench.ts",
        "src/**/*.gen.ts",
      ],
    },
  },
});
