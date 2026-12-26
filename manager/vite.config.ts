// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference types="vitest/config" />

import { layers, lyraLayers, reactCompiler } from "@synnaxlabs/vite-plugin";
import react from "@vitejs/plugin-react";
import { playwright } from "@vitest/browser-playwright";
import * as path from "path";
import { defineConfig } from "vite";

const repoRoot = path.resolve(import.meta.dirname, "..");

export default defineConfig({
  clearScreen: false,
  server: {
    host: "127.0.0.1",
    port: Number(process.env.SYNNAX_MANAGER_PORT ?? 5180),
    strictPort: true,
  },
  resolve: { tsconfigPaths: true },
  envPrefix: ["VITE_", "TAURI_ENV_"],
  // The tool's own CSS, left unlayered, overrides Lyra's.
  css: { postcss: { plugins: [layers(lyraLayers(repoRoot))] } },
  plugins: [react(), reactCompiler()],
  build: {
    target: process.env.TAURI_ENV_PLATFORM === "windows" ? "chrome125" : "safari17.4",
  },
  test: {
    testTimeout: 15_000,
    coverage: {
      include: ["src/**/*.ts", "src/**/*.tsx"],
      exclude: ["src/**/*.spec.ts", "src/**/*.spec.tsx", "src/**/testutil/**"],
    },
    projects: [
      {
        extends: true,
        test: {
          name: "jsdom",
          environment: "jsdom",
          setupFiles: ["src/testutil/setup.ts"],
          include: ["src/**/*.spec.{ts,tsx}"],
          exclude: ["**/node_modules/**", "src/**/*.browser.spec.tsx"],
        },
      },
      {
        extends: true,
        test: {
          name: "browser",
          setupFiles: ["src/testutil/browser.ts"],
          include: ["src/**/*.browser.spec.tsx"],
          browser: {
            enabled: true,
            headless: true,
            provider: playwright(),
            // Windows shows the pages in Chromium, and macOS in WebKit.
            instances: [
              { browser: "chromium", name: "chromium" },
              { browser: "webkit", name: "webkit" },
            ],
          },
        },
      },
    ],
  },
});
