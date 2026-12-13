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

import { DIRECTORIES } from "./scripts/directories";

export default defineConfig({
  base: "/x/",
  plugins: [
    lib({ name: "x", transpiled: true, namespaces: true, directories: DIRECTORIES }),
  ],
  test: {
    // The module runner wraps each export in a getter, which adds a cost to each call
    // across modules that a production bundle does not pay. Benches compare cases
    // under the same cost, so the warning is off.
    benchmark: { suppressExportGetterWarnings: true },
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
