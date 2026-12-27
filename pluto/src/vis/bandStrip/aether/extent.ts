// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, type color } from "@synnaxlabs/x";

// The room past the first and last thresholds, as a part of the range they cover.
const MARGIN = 0.25;

/**
 * Picks the values at the ends of a strip from its thresholds alone, so the strip does
 * not move as its value does. A strip with no threshold below 0 starts at 0.
 * @param bands - The bands, in ascending order of threshold.
 */
export const extent = (bands: color.Band[]): bounds.Bounds => {
  const first = bands[0]?.threshold ?? 0;
  const last = bands.at(-1)?.threshold ?? 0;
  const margin = (range: number, end: number): number =>
    MARGIN * (range || Math.abs(end) || 1);
  const lower = first >= 0 ? 0 : first - margin(last - first, first);
  return { lower, upper: last + margin(last - lower, last) };
};

/** @returns where value sits along the extent, from 0 to 1. */
export const position = ({ lower, upper }: bounds.Bounds, value: number): number =>
  bounds.clamp({ lower: 0, upper: 1 }, (value - lower) / (upper - lower));
