// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { preview, type PreviewServer } from "vite";

import type { Core } from "../scripts/coreURL.ts";

/**
 * Serves a Console build and passes each API request to the Core, as a Core that embeds
 * the build does. A browser Console connects to the origin of its page.
 */
export const serve = async (
  dir: string,
  { host, port }: Core,
): Promise<PreviewServer> =>
  await preview({
    configFile: false,
    // The proxy logs an error for each socket that a closing page drops.
    logLevel: "silent",
    build: { outDir: dir },
    preview: {
      port: 0,
      proxy: { "/api": { target: `http://${host}:${port}`, ws: true } },
    },
  });
