// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, math, text, type xy } from "@synnaxlabs/x";

import type { ThemeSpec } from "@/theme/theme";

/**
 * @param size - The size of the text in pixels.
 * @returns the line height of the text in pixels. It is the line height of the level
 * with that size. Between two levels it follows a straight line from one to the other,
 * and past the last level it keeps the ratio of that level.
 */
export const lineHeight = (
  { typography, sizes: { base } }: ThemeSpec,
  size: number,
): number => {
  const levels = text.LEVELS.map((l): xy.Couple => {
    const { size, lineHeight } = typography[l];
    return [size, lineHeight];
  }).sort(compare.by(([size]) => size, compare.numbers));
  return math.interpolate(levels, size / base) * base;
};
