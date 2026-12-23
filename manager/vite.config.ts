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
  test: { globals: true, environment: "jsdom" },
});
