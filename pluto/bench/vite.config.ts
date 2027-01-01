// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { layers, plutoLayers, reactCompiler } from "@synnaxlabs/vite-plugin";
import react from "@vitejs/plugin-react";
import path from "path";
import { defineConfig } from "vite";

const pluto = path.resolve(import.meta.dirname, "..");

// Builds the bench page from the Pluto source of this checkout, compiled as the Console
// compiles it. The driver copies this file and the page into the base arm's checkout.
export default defineConfig({
  root: path.resolve(import.meta.dirname, "page"),
  base: "./",
  resolve: { alias: { "@": path.resolve(pluto, "src") } },
  css: { postcss: { plugins: [layers(plutoLayers(path.resolve(pluto, "..")))] } },
  plugins: [react(), reactCompiler()],
  worker: { format: "es" },
  build: { emptyOutDir: true },
});
