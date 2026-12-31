// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { compare, text } from "@synnaxlabs/x";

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
  const levels = text.LEVELS.map((l) => typography[l]).sort(
    compare.by((l) => l.size, compare.numbers),
  );
  const target = size / base;
  const i = levels.findIndex((l) => l.size >= target);
  if (i <= 0) {
    const end = levels[i === 0 ? 0 : levels.length - 1];
    return end.lineHeight * (target / end.size) * base;
  }
  const [below, above] = [levels[i - 1], levels[i]];
  const slope = (above.lineHeight - below.lineHeight) / (above.size - below.size);
  return (above.lineHeight - (above.size - target) * slope) * base;
};
