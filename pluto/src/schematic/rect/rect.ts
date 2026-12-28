// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";

/** Rect is a box as its four edges, so a test of one allocates nothing. */
export interface Rect {
  left: number;
  right: number;
  top: number;
  bottom: number;
}

/** construct returns the edges of b, grown by margin on each side. */
export const construct = (b: box.Box, margin = 0): Rect => ({
  left: box.left(b) - margin,
  right: box.right(b) + margin,
  top: box.top(b) - margin,
  bottom: box.bottom(b) + margin,
});

/** bounds returns the edges around points[from] up to points[to - 1], grown by margin
 * on each side. */
export const bounds = (
  points: xy.XY[],
  margin = 0,
  from = 0,
  to = points.length,
): Rect => {
  let left = Infinity;
  let right = -Infinity;
  let top = Infinity;
  let bottom = -Infinity;
  for (let i = from; i < to; i++) {
    const { x, y } = points[i];
    left = Math.min(left, x);
    right = Math.max(right, x);
    top = Math.min(top, y);
    bottom = Math.max(bottom, y);
  }
  return {
    left: left - margin,
    right: right + margin,
    top: top - margin,
    bottom: bottom + margin,
  };
};

/** join returns the edges around both rects. */
export const join = (a: Rect, b: Rect): Rect => ({
  left: Math.min(a.left, b.left),
  right: Math.max(a.right, b.right),
  top: Math.min(a.top, b.top),
  bottom: Math.max(a.bottom, b.bottom),
});

/** translate returns r moved by shift. */
export const translate = (r: Rect, { x, y }: xy.XY): Rect => ({
  left: r.left + x,
  right: r.right + x,
  top: r.top + y,
  bottom: r.bottom + y,
});

/** overlaps returns whether the insides of two rects meet. */
export const overlaps = (a: Rect, b: Rect): boolean =>
  a.right > b.left && a.left < b.right && a.bottom > b.top && a.top < b.bottom;

/** ofLine returns the edges of each part of a line of the given width. */
export const ofLine = (points: xy.XY[], width: number): Rect[] =>
  points.slice(1).map((q, i) => {
    const p = points[i];
    const half = width / 2;
    return {
      left: Math.min(p.x, q.x) - half,
      top: Math.min(p.y, q.y) - half,
      right: Math.max(p.x, q.x) + half,
      bottom: Math.max(p.y, q.y) + half,
    };
  });

/** CELL is the side of the square cells that index rects. */
const CELL = 64;

const cellOf = (v: number): number => Math.floor(v / CELL);

const cellKey = (cx: number, cy: number): number => cx * 1_048_576 + cy;

/** Cells indexes rects by the cells they touch, so a test reads only those near it. */
export class Cells {
  private readonly rects: Rect[] = [];
  private readonly cells = new Map<number, number[]>();
  /** seen holds the last test that read each rect, so a test reads a rect once. */
  private readonly seen: number[] = [];
  private test = 0;

  constructor(rects: Iterable<Rect> = []) {
    for (const r of rects) this.add(r);
  }

  add(r: Rect): void {
    const i = this.rects.push(r) - 1;
    this.seen.push(0);
    for (let cx = cellOf(r.left); cx <= cellOf(r.right); cx++)
      for (let cy = cellOf(r.top); cy <= cellOf(r.bottom); cy++) {
        const k = cellKey(cx, cy);
        const cell = this.cells.get(k);
        if (cell == null) this.cells.set(k, [i]);
        else cell.push(i);
      }
  }

  /**
   * covered returns how much of an area the rects cover. It stops once the sum passes
   * limit. It leaves out a rect that skips returns true for.
   */
  covered(area: Rect, limit = Infinity, skips?: (r: Rect) => boolean): number {
    const test = ++this.test;
    let sum = 0;
    for (let cx = cellOf(area.left); cx <= cellOf(area.right); cx++)
      for (let cy = cellOf(area.top); cy <= cellOf(area.bottom); cy++) {
        const cell = this.cells.get(cellKey(cx, cy));
        if (cell == null) continue;
        for (const i of cell) {
          if (this.seen[i] === test) continue;
          this.seen[i] = test;
          const r = this.rects[i];
          const w = Math.min(r.right, area.right) - Math.max(r.left, area.left);
          const h = Math.min(r.bottom, area.bottom) - Math.max(r.top, area.top);
          if (w <= 0 || h <= 0 || skips?.(r) === true) continue;
          sum += w * h;
          if (sum > limit) return sum;
        }
      }
    return sum;
  }
}
