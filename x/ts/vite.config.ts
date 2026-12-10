// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/// <reference types="vitest/config" />

import { lib } from "@synnaxlabs/vite-plugin";
import { defineConfig } from "vite";

/** The folders under src/ that x exports but that its root barrel does not. */
export const DIRECTORIES = ["bench", "testutil"];

export default defineConfig({
  base: "/x/",
  plugins: [
    lib({ name: "x", transpiled: true, namespaces: true, directories: DIRECTORIES }),
  ],
  test: {
    setupFiles: ["src/testutil/setup.ts"],
    exclude: ["**/node_modules/**", "**/dist/**"],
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
