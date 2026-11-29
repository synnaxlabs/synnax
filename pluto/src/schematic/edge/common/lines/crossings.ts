// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";

/** Run is the drawn path of one line and its full width. */
export interface Run {
  key: string;
  points: xy.XY[];
  width: number;
}

/** Bridge is a point where a line passes over another. */
export interface Bridge {
  at: xy.XY;
  /** under is the full width of the line passed over. */
  under: number;
  /** below is the key of the line passed over. */
  below: string;
}

/** Gap is a point where another line passes over a line. */
export interface Gap {
  at: xy.XY;
  /** over is the full width of the line that passes over. */
  over: number;
}

/** AXIS is the off-axis drift that still counts as a straight run. */
const AXIS = 0.5;

/** TOUCH is how close to the end of a run a meeting counts as a touch, not a cross. */
const TOUCH = 0.5;

interface Span {
  key: string;
  width: number;
  /** at is the y of a horizontal span, or the x of a vertical one. */
  at: number;
  lo: number;
  hi: number;
}

const spansOf = (run: Run, horizontal: Span[], vertical: Span[]): void => {
  for (let i = 1; i < run.points.length; i++) {
    const a = run.points[i - 1];
    const b = run.points[i];
    const dx = Math.abs(b.x - a.x);
    const dy = Math.abs(b.y - a.y);
    const base = { key: run.key, width: run.width };
    if (dy <= AXIS && dx > AXIS)
      horizontal.push({
        ...base,
        at: a.y,
        lo: Math.min(a.x, b.x),
        hi: Math.max(a.x, b.x),
      });
    else if (dx <= AXIS && dy > AXIS)
      vertical.push({
        ...base,
        at: a.x,
        lo: Math.min(a.y, b.y),
        hi: Math.max(a.y, b.y),
      });
  }
};

const inside = (v: number, s: Span): boolean => v > s.lo + TOUCH && v < s.hi - TOUCH;

/**
 * bridges finds every point where two lines cross and gives it to the line that passes
 * over: the wider line, or the horizontal one when both are as wide. A line that ends
 * on another, or a corner that meets a corner, touches and does not cross.
 * @returns the bridges of each line that passes over another.
 */
export const bridges = (runs: Run[]): Map<string, Bridge[]> => {
  const horizontal: Span[] = [];
  const vertical: Span[] = [];
  for (const run of runs) spansOf(run, horizontal, vertical);
  const out = new Map<string, Bridge[]>();
  for (const h of horizontal)
    for (const v of vertical) {
      if (h.key === v.key || !inside(v.at, h) || !inside(h.at, v)) continue;
      const [over, under] = v.width > h.width ? [v, h] : [h, v];
      const bridge = { at: { x: v.at, y: h.at }, under: under.width, below: under.key };
      const list = out.get(over.key);
      if (list == null) out.set(over.key, [bridge]);
      else list.push(bridge);
    }
  return out;
};
