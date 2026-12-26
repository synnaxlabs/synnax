// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, type dimensions, type xy } from "@synnaxlabs/x";

/** A square region of an image, in pixels of the image. */
export interface Square extends xy.XY {
  side: number;
}

/** @returns the largest square centered in an image. */
export const center = ({ width, height }: dimensions.Dimensions): Square => {
  const side = Math.min(width, height);
  return { x: (width - side) / 2, y: (height - side) / 2, side };
};

/**
 * Follows a square through a clockwise quarter turn of its image.
 * @param image - The size of the image before the turn.
 */
export const rotate = (
  { height }: dimensions.Dimensions,
  { x, y, side }: Square,
): Square => ({ x: height - y - side, y: x, side });

/** @returns the square moved the least distance that puts it inside the image. */
export const contain = (
  { width, height }: dimensions.Dimensions,
  { x, y, side }: Square,
): Square => ({
  x: bounds.clamp({ lower: 0, upper: width - side }, x),
  y: bounds.clamp({ lower: 0, upper: height - side }, y),
  side,
});
