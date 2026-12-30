// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Direction } from "@/components/stream/diagrams/types";

const CORNER_RADIUS = 8;

/** A path that turns at right angles, halfway along the direction of the flow. */
export const manhattanPath = (
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  direction: Direction,
): string => {
  // A path down is a path to the right with its axes swapped.
  if (direction === "down") return bend(y1, x1, y2, x2, (y, x) => `${x},${y}`);
  return bend(x1, y1, x2, y2, (x, y) => `${x},${y}`);
};

const bend = (
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  point: (x: number, y: number) => string,
): string => {
  const midX = (x1 + x2) / 2;
  if (Math.abs(y1 - y2) < 1) return `M${point(x1, y1)} L${point(x2, y2)}`;
  const dy = y2 > y1 ? 1 : -1;
  const absD = Math.abs(y2 - y1);
  const cr = Math.min(CORNER_RADIUS, absD / 2, Math.abs(midX - x1) / 2);
  return [
    `M${point(x1, y1)}`,
    `L${point(midX - cr, y1)}`,
    `Q${point(midX, y1)} ${point(midX, y1 + dy * cr)}`,
    `L${point(midX, y2 - dy * cr)}`,
    `Q${point(midX, y2)} ${point(midX + cr, y2)}`,
    `L${point(x2, y2)}`,
  ].join(" ");
};

export const manhattanMidpoint = (
  x1: number,
  y1: number,
  x2: number,
  y2: number,
): { x: number; y: number } => ({
  x: (x1 + x2) / 2,
  y: (y1 + y2) / 2,
});
