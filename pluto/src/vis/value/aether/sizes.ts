// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { text } from "@/text/aether";

/** The points of a line from the font size of a number to another size, in pixels. */
type Curve = readonly (readonly [fontSize: number, size: number])[];

/** The font size of the units beside a number. */
const UNITS: Curve = [
  [12, 11],
  [14, 13],
  [16, 14],
  [21, 16],
  [27, 21],
  [33, 27],
];

/** The height of the box around a number: the heights of the five control sizes. */
const BOX: Curve = [
  [12, 21],
  [14, 24],
  [16, 28],
  [21, 36],
  [27, 48],
];

/** Follows the curve in whole pixels. Past either end it keeps the ratio of that end. */
const follow = (curve: Curve, fontSize: number): number => {
  const i = curve.findIndex(([at]) => at >= fontSize);
  if (i <= 0) {
    const [at, size] = curve[i === 0 ? 0 : curve.length - 1];
    return Math.round((fontSize * size) / at);
  }
  const [[x0, y0], [x1, y1]] = [curve[i - 1], curve[i]];
  return Math.round(y0 + ((fontSize - x0) * (y1 - y0)) / (x1 - x0));
};

/** @returns how the units beside a number of the font size draw. */
export const unitsLook = (fontSize: number): text.Look => ({
  size: follow(UNITS, fontSize),
  weight: 400,
});

/** @returns the height of the box around a number of the font size, in pixels. */
export const boxHeight = (fontSize: number): number => follow(BOX, fontSize);
