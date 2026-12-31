// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { satteri } from "@astrojs/markdown-satteri";
import mdx from "@astrojs/mdx";
import react from "@astrojs/react";
import vercel from "@astrojs/vercel";
import { grammar } from "@synnaxlabs/arc";
import { CDN } from "@synnaxlabs/site-common/cdn";
import { jitless, policy } from "@synnaxlabs/site-common/csp";
import { integration } from "@synnaxlabs/site-common/integration";
import { symbols, theme } from "@synnaxlabs/site-common/shiki";
import { headingLevels } from "@synnaxlabs/site-common/util/headingLevels";
import { inlineCode } from "@synnaxlabs/site-common/util/inlineCode";
import { outline } from "@synnaxlabs/site-common/util/outline";
import { quantities } from "@synnaxlabs/site-common/util/quantities";
import { defineConfig } from "astro/config";

export default defineConfig({
  integrations: [
    integration({
      scheme: "dark",
      layersBelow: [{ name: "reset", files: /\/www\/src\/styles\/reset\.css$/ }],
    }),
    react(),
    mdx(),
    jitless(),
  ],
  adapter: vercel(),
  security: {
    csp: policy({
      sources: {
        "connect-src": ["'self'", "https://formspree.io"],
        "img-src": ["'self'", "data:", CDN],
        "media-src": ["'self'", CDN],
      },
      posthogAllowed: true,
      vercelEnv: process.env.VERCEL_ENV,
    }),
  },
  // Pictures from the CDN are fetched and re-encoded at build time.
  image: { domains: [new URL(CDN).hostname] },
  // Astro leaves the inlined styles of a content collection entry out of the hashes in
  // the Content Security Policy, so a browser would block them.
  build: { inlineStylesheets: "never" },
  markdown: {
    processor: satteri({
      hastPlugins: [outline, headingLevels, inlineCode, quantities],
    }),
    shikiConfig: { theme, langs: [grammar], transformers: [symbols] },
  },
  site: "https://www.synnaxlabs.com",
});
