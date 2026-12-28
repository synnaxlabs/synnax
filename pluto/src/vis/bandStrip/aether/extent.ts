// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, color } from "@synnaxlabs/x";

// The room past the last limit of a strip that starts at 0, as a part of the strip
// before it.
const MARGIN = 0.25;
// The room past the first and last limits of any other strip, as a part of the range
// between them, so a value past either one has room to move.
const OPEN_MARGIN = 0.35;
// How far past an end a value goes before it is off the strip, as a part of the strip.
// Without it, the noise of a sensor at 0 would cross the end of a strip all the time.
const TOLERANCE = 0.02;

/**
 * Whether a value in the band is not as it should be. A band with no color says nothing
 * about its values.
 */
export const isOffNominal = ({ normal, color: c }: color.Band): boolean =>
  !normal && color.opacity(c) > 0;

/**
 * Whether the lowest band has no low end. An off-nominal band under a normal one is a
 * low limit, so it holds every value below that limit.
 * @param bands - The bands, in ascending order of threshold.
 */
export const isOpenBelow = (bands: color.Band[]): boolean =>
  bands.length > 0 && isOffNominal(bands[0]) && bands.some(({ normal }) => normal);

/**
 * Picks the values at the ends of a strip from its bands alone, so the strip does not
 * move as its value does. A strip with no low limit and no threshold below 0 starts at
 * 0. Any other strip reaches past its first and last limits.
 * @param bands - The bands, in ascending order of threshold.
 */
export const extent = (bands: color.Band[]): bounds.Bounds => {
  const isOpen = isOpenBelow(bands);
  const first = bands.at(isOpen ? 1 : 0)?.threshold ?? 0;
  const last = bands.at(-1)?.threshold ?? 0;
  if (!isOpen && first >= 0) return { lower: 0, upper: last + MARGIN * (last || 1) };
  // One limit has no range, so the strip reaches as far past it as it is from 0.
  const room = first === last ? Math.abs(last) || 1 : OPEN_MARGIN * (last - first);
  return { lower: first - room, upper: last + room };
};

/** @returns where value sits along the extent, from 0 to 1. */
export const position = ({ lower, upper }: bounds.Bounds, value: number): number =>
  bounds.clamp({ lower: 0, upper: 1 }, (value - lower) / (upper - lower));

/** An end of a strip. */
export type End = "lower" | "upper";

/** @returns the end of the extent that value is past, or null when it is on it. */
export const pastEnd = (extent: bounds.Bounds, value: number): End | null => {
  const slack = TOLERANCE * bounds.span(extent);
  if (value < extent.lower - slack) return "lower";
  if (value > extent.upper + slack) return "upper";
  return null;
};

/** The part of a strip that a band covers, from 0 to 1. */
export interface Zone extends bounds.Bounds {
  band: color.Band;
}

/**
 * @param bands - The bands, in ascending order of threshold.
 * @returns the zone of each band, in the order of the bands.
 */
export const zones = (bands: color.Band[]): Zone[] => {
  const ends = extent(bands);
  const isOpen = isOpenBelow(bands);
  return bands.map((band, i) => {
    const next = bands.at(i + 1);
    return {
      band,
      lower: i === 0 && isOpen ? 0 : position(ends, band.threshold),
      upper: next == null ? 1 : position(ends, next.threshold),
    };
  });
};

/**
 * Finds the parts of a strip where a value is as it should be: its normal bands, or
 * with none, the part below its first off-nominal band. A strip with no such part does
 * not tell its good values from the rest: any of its bands can be the good one.
 * @param bands - The bands, in ascending order of threshold.
 */
export const nominalZones = (bands: color.Band[]): bounds.Bounds[] => {
  if (bands.some(({ normal }) => normal))
    return zones(bands)
      .filter(({ band }) => band.normal)
      .map(({ lower, upper }) => ({ lower, upper }));
  const first = bands.find(isOffNominal);
  const upper = first == null ? 1 : position(extent(bands), first.threshold);
  return upper > 0 ? [{ lower: 0, upper }] : [];
};
