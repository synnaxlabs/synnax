// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import SIZES from "./sizes.json";

export interface Size {
  width: number;
  height: number;
}

/** The recorded size of each image, by URL. */
export const RECORDED: Readonly<Record<string, Size>> = SIZES;

const sizes: Readonly<Record<string, Size | undefined>> = RECORDED;

/**
 * Gives the size in pixels of an image on the CDN, from the sizes that
 * `pnpm image-sizes` recorded, so a build does not fetch the image. Throws for an image
 * with no recorded size.
 */
export const size = (url: string): Size => {
  const found = sizes[url];
  if (found == null)
    throw new Error(
      `no recorded size for ${url}: run pnpm --filter @synnaxlabs/site-common image-sizes ${url}`,
    );
  return found;
};
