// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { image } from "@synnaxlabs/site-common/image";

import type { Check } from "@/util/checks/check";

/** Measures the size of the image at a URL. */
export type Measure = (url: string) => Promise<image.Size>;

/**
 * Verifies that each recorded image size matches the image on the CDN, which can change
 * at the same URL. An image it cannot measure is a warning.
 */
export const sizes = (
  recorded: Readonly<Record<string, image.Size>>,
  measure: Measure,
): Check => ({
  name: "sizes",
  finish: async (ctx, report, progress) => {
    const entries = Object.entries(recorded);
    let done = 0;
    await Promise.all(
      entries.map(async ([url, { width, height }]) => {
        try {
          const size = await measure(url);
          if (size.width !== width || size.height !== height)
            report(
              `${url} is ${size.width}x${size.height}, not its recorded ${width}x${height}: ` +
                `run pnpm --filter @synnaxlabs/site-common image-sizes ${url}`,
            );
        } catch (e) {
          ctx.warn(`cannot measure ${url}: ${String(e)}`, null);
        } finally {
          progress(++done, entries.length);
        }
      }),
    );
  },
});
