// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { layers, lyraLayers } from "@synnaxlabs/vite-plugin";
import { playwright } from "@vitest/browser-playwright";
import path from "path";
import { configDefaults, defineConfig } from "vitest/config";
import type { BrowserCommand } from "vitest/node";

const BROWSER_SPECS = "src/**/*.browser.spec.tsx";

/** Renders the page of a spec as a system set to a light or a dark theme does. */
const emulateColorScheme: BrowserCommand<["light" | "dark"]> = async (
  { page },
  colorScheme,
) => await page.emulateMedia({ colorScheme });

export default defineConfig({
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  test: {
    projects: [
      {
        extends: true,
        test: {
          name: "node",
          environment: "node",
          globalSetup: ["src/server/db/template.ts"],
          exclude: [...configDefaults.exclude, BROWSER_SPECS],
        },
      },
      {
        extends: true,
        // Specs see the cascade layers of production.
        css: {
          postcss: {
            plugins: [layers(lyraLayers(path.resolve(import.meta.dirname, "../..")))],
          },
        },
        test: {
          name: "browser",
          include: [BROWSER_SPECS],
          browser: {
            enabled: true,
            headless: true,
            provider: playwright(),
            commands: { emulateColorScheme },
            // V8 coverage reads only Chromium, so `cov` leaves out WebKit.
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
