// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** WALL is the thickness of a pipe, jacket or vessel wall in diagram units. */
export const WALL = 1.5;

/** WIDTHS holds the outside widths for the four pipe sizes, in diagram units. */
export const WIDTHS = [6, 10, 14, 20] as const;
export const [SMALL, DEFAULT_WIDTH] = WIDTHS;

/** An impulse tube takes size 1. Where its mounting block is narrower, the walls
 * and bore shrink together. */
export const impulse = (room: number): { outer: number; inner: number } => {
  const outer = Math.min(SMALL, room);
  return { outer, inner: outer * ((SMALL - 2 * WALL) / SMALL) };
};

/** Tube is the tube of a pipe, as the symbol it meets sees it. */
export interface Tube {
  /** width is the outer width of the tube. */
  width: number;
  /** inner is the outer width of the tube inside a jacket, absent with no jacket. */
  inner?: number;
}
