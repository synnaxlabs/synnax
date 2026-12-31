// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import mdx from "@astrojs/mdx";
import react from "@astrojs/react";
import { CDN } from "@synnaxlabs/site-common/cdn";
import { integration } from "@synnaxlabs/site-common/integration";
import { getViteConfig } from "astro/config";
import type { ViteUserConfigFn } from "vitest/config";

const config: ViteUserConfigFn = getViteConfig(
  {
    test: {
      environment: "jsdom",
      setupFiles: ["src/testutil/setup.ts"],
      unstubGlobals: true,
      restoreMocks: true,
    },
  },
  {
    root: import.meta.dirname,
    // Knip loads this file before Arc is built, and `astro.config.ts` imports Arc.
    configFile: false,
    // Specs see the color scheme and the image URLs of production.
    image: { domains: [new URL(CDN).hostname] },
    integrations: [integration({ scheme: "dark" }), react(), mdx()],
  },
);

export default config;
