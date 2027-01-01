// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Color, opacity } from "@/color/color";
import { fromGradient } from "@/color/gradient";
import type { Band, Scale } from "@/color/types.gen";

/** @returns the bands in ascending order of threshold. */
export const sortBands = (bands: Band[]): Band[] =>
  [...bands].sort((a, b) => a.threshold - b.threshold);

/**
 * Whether a value in the band is not as it should be. A band with no color says nothing
 * about its values.
 */
export const isOffNominal = ({ normal, color }: Band): boolean =>
  !normal && opacity(color) > 0;

/**
 * Whether the lowest band has no low end. An off-nominal band under a normal one is a
 * low limit, so it holds every value below that limit.
 * @param bands - The bands, in the order of {@link sortBands}.
 */
export const isOpenBelow = (bands: Band[]): boolean => {
  const [lowest] = bands;
  return lowest != null && isOffNominal(lowest) && bands.some(({ normal }) => normal);
};

/** Where a value falls on a scale. */
export interface ScaleMatch {
  /** The band that owns the value. */
  band: Band;
  /** The color of the scale at the value. */
  color: Color;
}

/**
 * Finds where a value falls on a scale. A band owns the values at or above its
 * threshold and below the next higher threshold. The lowest band also owns the values
 * below its threshold when it {@link isOpenBelow}.
 * @param scale - The scale, whose bands {@link sortBands} put in order.
 * @param value - The value to find.
 * @returns the match, or null when no band owns the value or it is NaN.
 */
export const matchScale = (
  { bands, smooth }: Scale,
  value: number,
): ScaleMatch | null => {
  let i = bands.findLastIndex(({ threshold }) => threshold <= value);
  if (i < 0 && !Number.isNaN(value) && isOpenBelow(bands)) i = 0;
  const band = i < 0 ? undefined : bands[i];
  if (band == null) return null;
  const next = bands.at(i + 1);
  if (!smooth || next == null) return { band, color: band.color };
  const color = fromGradient(
    [
      { position: band.threshold, color: band.color },
      { position: next.threshold, color: next.color },
    ],
    value,
  );
  return { band, color };
};
