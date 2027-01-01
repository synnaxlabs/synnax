// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, color, type endpoints } from "@synnaxlabs/x";

// How far past an end a value goes before it is off the track, as a part of the track.
// Without it, the noise of a sensor at 0 would cross the end of a track all the time.
const TOLERANCE = 0.02;

/** @returns where value sits from one end to the other, where the ends are 0 and 1. */
const ratio = ({ lower, upper }: endpoints.Endpoints, value: number): number =>
  lower === upper ? 0 : (value - lower) / (upper - lower);

/**
 * @param ends - The values at the two ends, which can go from high to low.
 * @returns where value sits between the ends, from 0 to 1. Two equal ends have no
 * space between them, so each value sits at 0.
 */
export const position = (ends: endpoints.Endpoints, value: number): number =>
  bounds.clamp({ lower: 0, upper: 1 }, ratio(ends, value));

/** An end of a track: lower is where it starts. */
export type End = "lower" | "upper";

/** @returns the end that value is past, or null when it is between them. */
export const pastEnd = (ends: endpoints.Endpoints, value: number): End | null => {
  const at = ratio(ends, value);
  if (at < -TOLERANCE) return "lower";
  if (at > 1 + TOLERANCE) return "upper";
  return null;
};

/** The part of a track that a band covers, from 0 to 1. */
export interface Zone extends bounds.Bounds {
  band: color.Band;
}

/**
 * @param bands - The bands, in ascending order of threshold.
 * @param ends - The values at the two ends of the track.
 * @returns the zone of each band, in the order of the bands.
 */
export const zones = (bands: color.Band[], ends: endpoints.Endpoints): Zone[] => {
  const isOpen = color.isOpenBelow(bands);
  return bands.map((band, i) => {
    const from = i === 0 && isOpen ? -Infinity : band.threshold;
    const to = bands.at(i + 1)?.threshold ?? Infinity;
    return { band, ...between(ends, from, to) };
  });
};

// between returns the part of a track that holds the values from one to the other.
const between = (
  ends: endpoints.Endpoints,
  from: number,
  to: number,
): bounds.Bounds => {
  const [a, b] = [position(ends, from), position(ends, to)];
  return a < b ? { lower: a, upper: b } : { lower: b, upper: a };
};

/**
 * Finds the parts of a track where a value is as it should be: every part that no
 * off-nominal band covers.
 * @param bands - The bands, in ascending order of threshold.
 * @param ends - The values at the two ends of the track.
 */
export const nominalZones = (
  bands: color.Band[],
  ends: endpoints.Endpoints,
): bounds.Bounds[] => {
  const nominal = zones(bands, ends).filter(({ band }) => !color.isOffNominal(band));
  const unowned = unownedZone(bands, ends);
  return unowned == null ? nominal : [unowned, ...nominal];
};

/**
 * @returns the part of a track that no band owns, below the lowest threshold, or null
 * when the bands own all of it.
 */
export const unownedZone = (
  bands: color.Band[],
  ends: endpoints.Endpoints,
): bounds.Bounds | null => {
  if (bands.length > 0 && color.isOpenBelow(bands)) return null;
  const zone = between(ends, -Infinity, bands.at(0)?.threshold ?? Infinity);
  return zone.upper > zone.lower ? zone : null;
};
