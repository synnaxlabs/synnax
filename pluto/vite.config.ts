// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference types="vitest/config" />

import { layers, lib, plutoLayers, testCore } from "@synnaxlabs/vite-plugin";
import react from "@vitejs/plugin-react";
import { playwright } from "@vitest/browser-playwright";
import path from "path";
import { defineConfig, esmExternalRequirePlugin } from "vite";

// The fields of an unhandled error that Vitest passes to `onUnhandledError`. A browser
// error also carries its source-mapped frames.
interface UnhandledError {
  name?: string;
  message: string;
  stack?: string;
  stacks?: Array<{ file: string }>;
}

// Vite and Vitest split a whole dependency chunk into tokens when it has a URL from
// `import.meta.url`. For the two largest chunks of Monaco, that blocks the server, and
// with it every running spec, for seconds. These modules cause it, and the specs use
// none of their URLs. A URL that one of them makes without a base throws.
const MONACO_URL_MODULES = new RegExp(
  `/monaco-vscode-(?:${[
    "api/vscode/src/vs/base/common/network",
    "api/vscode/src/vs/editor/standalone/browser/services/standaloneWebWorkerService",
    "extensions-service-override/index",
    "extensions-service-override/vscode/src/vs/workbench/services/extensions/browser/webWorkerExtensionHost",
  ].join("|")})\\.js$`,
);

export default defineConfig({
  base: "/pluto/",
  define: { CORE_PORT: Number(process.env.SYNNAX_TEST_PORT ?? 9090) },
  plugins: [
    esmExternalRequirePlugin({ external: [/^react(-dom)?(\/.*)?$/] }),
    react(),
    // Pluto's maps are 17MB gzipped, mostly sourcesContent from bundled dependencies,
    // so they stay out of the tarball. Every other package publishes its maps.
    lib({ name: "pluto", publishSourcemaps: false, reactCompiled: true }),
  ],
  build: {
    lib: {
      entry: {
        index: path.resolve(".", "src/index.ts"),
        ether: path.resolve(".", "src/ether.ts"),
        testutil: path.resolve(".", "src/testutil/index.ts"),
      },
    },
    rolldownOptions: {
      external: [
        "vitest",
        /^@vitest\//,
        // A bundled copy would ignore the Testing Library config of the spec runner.
        /^@testing-library\//,
        "react-hook-form",
        /^zod(\/|$)/,
        "@synnaxlabs/x",
        /^@synnaxlabs\/lyra\//,
        "@synnaxlabs/client",
        "@synnaxlabs/alamos",
        "@synnaxlabs/freighter",
        /^@fontsource(-variable)?\//,
      ],
      output: {
        globals: {
          react: "React",
          "react-dom": "ReactDOM",
        },
        preserveModules: false,
      },
    },
  },
  test: {
    globals: true,
    provide: testCore(),
    // vscode-languageclient's "./browser" entry only resolves under the "browser"
    // exports condition, which Vitest's node-based resolver does not apply.
    alias: {
      "vscode-languageclient/browser": path.resolve(
        ".",
        "node_modules/vscode-languageclient/lib/browser/main.js",
      ),
    },
    testTimeout: 15_000,
    // A Core write can take more than the 1 s default, so polls wait as long as Testing
    // Library does.
    expect: { poll: { timeout: 5000 } },
    // Monaco rejects a pending debounce with its CancellationError when an editor
    // closes, and leaves the rejection unhandled. VS Code drops that error as expected,
    // so the specs do too. The raw stack of a browser error can name an optimized
    // chunk, so the source-mapped frames are checked as well.
    onUnhandledError: (error: UnhandledError) =>
      !(
        error.name === "Canceled" &&
        error.message === "Canceled" &&
        [error.stack, ...(error.stacks ?? []).map((frame) => frame.file)].some(
          (location) => location?.includes("monaco-vscode-api") === true,
        )
      ),
    coverage: {
      include: ["src/**/*.ts", "src/**/*.tsx"],
      exclude: [
        "src/**/*.spec.ts",
        "src/**/*.spec.tsx",
        "src/**/*.bench.ts",
        "src/**/*.bench.tsx",
      ],
    },
    projects: [
      {
        extends: true,
        test: {
          name: "jsdom",
          environment: "jsdom",
          setupFiles: ["src/testutil/setup.ts"],
          include: ["src/**/*.spec.{ts,tsx}", "bench/*.spec.ts"],
          exclude: [
            "**/node_modules/**",
            "**/dist/**",
            "src/**/*.browser.spec.{ts,tsx}",
            "src/**/*.builtins.spec.{ts,tsx}",
          ],
        },
      },
      {
        extends: true,
        test: {
          // Every spec file shares the built-in records of one Core, so the specs that
          // change them run one file at a time, after every other spec.
          name: "builtins",
          environment: "jsdom",
          setupFiles: ["src/testutil/setup.ts"],
          include: ["src/**/*.builtins.spec.{ts,tsx}"],
          fileParallelism: false,
          sequence: { groupOrder: 1 },
        },
      },
      {
        extends: true,
        optimizeDeps: {
          rolldownOptions: {
            plugins: [
              {
                name: "monaco-urls",
                transform: {
                  filter: { id: MONACO_URL_MODULES },
                  handler: (code) => code.replaceAll("import.meta.url", "undefined"),
                },
              },
            ],
          },
        },
        // Specs see the cascade layers of production.
        css: {
          postcss: {
            plugins: [layers(plutoLayers(path.resolve(import.meta.dirname, "..")))],
          },
        },
        test: {
          name: "browser",
          setupFiles: ["src/testutil/browser.ts"],
          include: ["src/**/*.browser.spec.{ts,tsx}"],
          browser: {
            enabled: true,
            headless: true,
            provider: playwright(),
            // V8 coverage reads only Chromium, so `cov` leaves out WebKit.
            instances: [
              { browser: "chromium", name: "chromium" },
              { browser: "webkit", name: "webkit" },
            ],
            commands: {
              emulateReducedMotion: async ({ page }, reduced: boolean) =>
                page.emulateMedia({
                  reducedMotion: reduced ? "reduce" : "no-preference",
                }),
            },
          },
        },
      },
    ],
  },
});
