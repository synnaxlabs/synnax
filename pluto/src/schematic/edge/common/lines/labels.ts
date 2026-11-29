// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { box, xy } from "@synnaxlabs/x";

/** CHAR is the width of one label character per pixel of font size, letter spacing
 * included. */
const CHAR = 0.62;
/** CLEAR is the free length a part keeps on each side of a label the layout places. */
const CLEAR = 24;
/** PAD is the least gap between a label and either end of its part. */
const PAD = 4;
/** GAP is the clear space between the side of a line and its label. */
export const GAP = 5;
/** ASCENT and DESCENT are how far a label reaches above and below its baseline, per
 * pixel of font size. */
const ASCENT = 1;
const DESCENT = 0.2;

/** Label is one copy of a line's label, laid out for drawing. */
export interface Label {
  text: string;
  /** size is the font size of the text in pixels. */
  size: number;
  /** at is the center of the label's baseline. */
  at: xy.XY;
  /** angle is the turn of the text in degrees, from -90 up to 90, so the text reads
   * from left to right, or from bottom to top. */
  angle: number;
  /** along is where the label sits on its line, from 0 at the source to 1 at the
   * target. */
  along: number;
  /** below is true when the label sits on the other side of its line: below it, or
   * right of it. */
  below: boolean;
  /** index is the copy's index in the stored positions of its line, or -1 for the copy
   * that the layout places. */
  index: number;
  /** group is the key of the lines that share the label. */
  group: string;
  /** copies is how many copies of the label its group shows. */
  copies: number;
}

/** Labeled is a drawn line and the label it carries, if any. */
export interface Labeled {
  key: string;
  points: xy.XY[];
  width: number;
  /** ends are the keys of the symbols at the two ends of the line. */
  ends: [string, string];
  /** label is the text of the line's label, its font size in pixels, and the stored
   * positions of its copies. */
  label?: { text: string; size: number; positions: schematic.EdgeLabelPosition[] };
}

/** Placed is the labels of each line, and the group of each line that has a label. */
export interface Placed {
  labels: Map<string, Label[]>;
  groups: Map<string, string>;
}

const clamp = (v: number, lo: number, hi: number): number =>
  Math.min(Math.max(v, lo), hi);

const lengthOf = (points: xy.XY[]): number => {
  let total = 0;
  for (let i = 1; i < points.length; i++)
    total += xy.distance(points[i - 1], points[i]);
  return total;
};

interface Nearest {
  /** a and b are the ends of the part nearest the point. */
  a: xy.XY;
  b: xy.XY;
  /** at is the length along the line to the point of the line nearest the point. */
  at: number;
}

const nearestOf = (points: xy.XY[], p: xy.XY): Nearest | null => {
  let nearest = Infinity;
  let found: Nearest | null = null;
  let walked = 0;
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]];
    const len = xy.distance(a, b);
    if (len === 0) continue;
    const t = clamp(
      ((p.x - a.x) * (b.x - a.x) + (p.y - a.y) * (b.y - a.y)) / len ** 2,
      0,
      1,
    );
    const d = xy.distance(p, { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t });
    if (d < nearest) {
      nearest = d;
      found = { a, b, at: walked + t * len };
    }
    walked += len;
  }
  return found;
};

/**
 * alongOf returns where the point of a line nearest p sits, from 0 at the first point
 * of the line to 1 at its last.
 */
export const alongOf = (points: xy.XY[], p: xy.XY): number => {
  const total = lengthOf(points);
  const nearest = nearestOf(points, p);
  return nearest == null || total === 0 ? 0 : nearest.at / total;
};

/**
 * belowOf returns true when p is on the other side of the part of a line nearest it:
 * below the part, or right of it. A label there sits below the line.
 */
export const belowOf = (points: xy.XY[], p: xy.XY): boolean => {
  const nearest = nearestOf(points, p);
  if (nearest == null) return false;
  const { a, b } = nearest;
  const r = (angleOf(a, b) * Math.PI) / 180;
  return (p.x - a.x) * Math.sin(r) - (p.y - a.y) * Math.cos(r) < 0;
};

/** angleOf returns the angle of text that runs along the part from a to b. Parts run
 * at multiples of 45°, so the angle rounds to a whole degree. */
const angleOf = (a: xy.XY, b: xy.XY): number => {
  const deg = Math.round((Math.atan2(b.y - a.y, b.x - a.x) * 180) / Math.PI);
  if (deg >= 90) return deg - 180;
  if (deg < -90) return deg + 180;
  return deg;
};

interface Spot {
  /** center is the point on the line under the middle of the label. */
  center: xy.XY;
  angle: number;
  along: number;
  /** below is true when the label sits on the other side of the line: below it, or
   * right of it. */
  below: boolean;
}

/** Type is the length and the font size of a label's text. */
interface Type {
  span: number;
  size: number;
}

/** spanOf returns the length of a label's text along its line. */
export const spanOf = ({ text, size }: { text: string; size: number }): number =>
  text.length * CHAR * size;

const typeOf = ({ label }: Labeled): Type => ({
  span: spanOf(label!),
  size: label!.size,
});

/** Rect is a box as its four edges, so a test of one allocates nothing. */
interface Rect {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

/** CELL is the side of the square cells that index blocks. */
const CELL = 64;

/** Blocks holds the boxes that labels keep clear of, indexed by the cells they touch,
 * so a test reads only the boxes near a label. */
interface Blocks {
  rects: Rect[];
  cells: Map<number, number[]>;
  /** seen holds the last test that read each rect, so a test reads a rect once. */
  seen: Uint32Array;
  test: number;
}

const cellOf = (v: number): number => Math.floor(v / CELL);

const cellKey = (cx: number, cy: number): number => cx * 1_048_576 + cy;

const indexOf = (rects: Rect[]): Blocks => {
  const cells = new Map<number, number[]>();
  rects.forEach((r, i) => {
    for (let cx = cellOf(r.left); cx <= cellOf(r.right); cx++)
      for (let cy = cellOf(r.top); cy <= cellOf(r.bottom); cy++) {
        const k = cellKey(cx, cy);
        const cell = cells.get(k);
        if (cell == null) cells.set(k, [i]);
        else cell.push(i);
      }
  });
  return { rects, cells, seen: new Uint32Array(rects.length), test: 0 };
};

/** baselineOf returns where the baseline of a label at spot sits, and the box the text
 * fills. */
const baselineOf = (
  { center, angle, below }: Spot,
  width: number,
  { span, size }: Type,
): { at: xy.XY; area: Rect } => {
  const r = (angle * Math.PI) / 180;
  const [dx, dy] = [Math.cos(r), Math.sin(r)];
  const [ux, uy] = [Math.sin(r), -Math.cos(r)];
  const [ascent, descent] = [ASCENT * size, DESCENT * size];
  const lift = below ? -(width / 2 + GAP + ascent) : width / 2 + GAP + descent;
  const at = { x: center.x + ux * lift, y: center.y + uy * lift };
  const half = span / 2;
  return {
    at,
    area: {
      left: at.x - Math.abs(dx) * half + Math.min(ux * ascent, -ux * descent),
      right: at.x + Math.abs(dx) * half + Math.max(ux * ascent, -ux * descent),
      top: at.y - Math.abs(dy) * half + Math.min(uy * ascent, -uy * descent),
      bottom: at.y + Math.abs(dy) * half + Math.max(uy * ascent, -uy * descent),
    },
  };
};

/** overlapOf returns how much of a label at spot the blocks cover. It stops once the
 * sum passes limit. */
const overlapOf = (
  spot: Spot,
  width: number,
  type: Type,
  blocks: Blocks,
  limit = Infinity,
): number => {
  const { area } = baselineOf(spot, width, type);
  const test = ++blocks.test;
  let sum = 0;
  for (let cx = cellOf(area.left); cx <= cellOf(area.right); cx++)
    for (let cy = cellOf(area.top); cy <= cellOf(area.bottom); cy++) {
      const cell = blocks.cells.get(cellKey(cx, cy));
      if (cell == null) continue;
      for (const i of cell) {
        if (blocks.seen[i] === test) continue;
        blocks.seen[i] = test;
        const b = blocks.rects[i];
        const w = Math.min(b.right, area.right) - Math.max(b.left, area.left);
        const h = Math.min(b.bottom, area.bottom) - Math.max(b.top, area.top);
        if (w <= 0 || h <= 0) continue;
        sum += w * h;
        if (sum > limit) return sum;
      }
    }
  return sum;
};

const clearAt = (spot: Spot, width: number, type: Type, blocks: Blocks): boolean =>
  overlapOf(spot, width, type, blocks, 0) === 0;

/** spotAt returns where a copy a person placed sits on a line. The copy stays on one
 * part, clear of its corners when the part has room, and on the side the person
 * chose. */
const spotAt = (
  line: Labeled,
  { along, below }: schematic.EdgeLabelPosition,
): Spot | null => {
  const { points } = line;
  const type = typeOf(line);
  const total = lengthOf(points);
  if (total === 0) return null;
  const target = clamp(along, 0, 1) * total;
  let walked = 0;
  let last = -1;
  for (let i = 1; i < points.length; i++)
    if (xy.distance(points[i - 1], points[i]) > 0) last = i;
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]];
    const len = xy.distance(a, b);
    if (len === 0) continue;
    if (target > walked + len && i !== last) {
      walked += len;
      continue;
    }
    const lo = type.span / 2 + PAD;
    const t = len >= 2 * lo ? clamp(target - walked, lo, len - lo) : len / 2;
    return {
      center: xy.translate(a, xy.scale(xy.sub(b, a), t / len)),
      angle: angleOf(a, b),
      along: (walked + t) / total,
      below,
    };
  }
  return null;
};

interface Candidate {
  line: Labeled;
  type: Type;
  spot: Spot;
  /** fits is true when the part has clear length on both sides of the label. */
  fits: boolean;
  /** level ranks the part: 0 for horizontal, 1 for any other. */
  level: number;
  len: number;
  /** shift is how far the label sits from the middle of its part. */
  shift: number;
}

/** STEP is how far apart best tries spots along a part. */
const STEP = 12;

const rank = (p: Candidate, q: Candidate): number =>
  Number(q.fits) - Number(p.fits) ||
  p.level - q.level ||
  q.len - p.len ||
  Number(p.spot.below) - Number(q.spot.below) ||
  Math.abs(p.shift) - Math.abs(q.shift);

/**
 * best returns where the label of a group goes when nobody placed it. It prefers
 * horizontal parts, then long parts, then the side above the line, then spots near the
 * middle of a part, and takes the first spot with room and clear space. Failing that,
 * it takes the spot that covers the least.
 */
const best = (
  members: Labeled[],
  blocks: Blocks,
): { line: Labeled; spot: Spot } | null => {
  const candidates: Candidate[] = [];
  for (const line of members) {
    const type = typeOf(line);
    const { span } = type;
    const total = lengthOf(line.points);
    let walked = 0;
    for (let i = 1; i < line.points.length; i++) {
      const [a, b] = [line.points[i - 1], line.points[i]];
      const len = xy.distance(a, b);
      if (len === 0) continue;
      const room = len / 2 - span / 2 - CLEAR;
      const shifts = [0];
      for (let k = 1; k * STEP <= room; k++) shifts.push(k * STEP, -k * STEP);
      for (const shift of shifts)
        for (const below of [false, true]) {
          const t = len / 2 + shift;
          candidates.push({
            line,
            type,
            fits: room >= 0,
            level: Math.abs(a.y - b.y) < 0.5 ? 0 : 1,
            len,
            shift,
            spot: {
              center: xy.translate(a, xy.scale(xy.sub(b, a), t / len)),
              angle: angleOf(a, b),
              along: (walked + t) / total,
              below,
            },
          });
        }
      walked += len;
    }
  }
  if (candidates.length === 0) return null;
  candidates.sort(rank);
  const clear = candidates.find(
    (c) => c.fits && clearAt(c.spot, c.line.width, c.type, blocks),
  );
  if (clear != null) return clear;
  let least = candidates[0];
  let covered = Infinity;
  for (const c of candidates) {
    const o = overlapOf(c.spot, c.line.width, c.type, blocks, covered);
    if (o < covered) [least, covered] = [c, o];
  }
  return least;
};

/** groupsOf joins lines with the same label text that meet at a symbol, keyed by the
 * least key among them. */
const groupsOf = (lines: Labeled[]): Map<string, Labeled[]> => {
  const parent = new Map<string, string>();
  const find = (k: string): string => {
    let root = k;
    while (parent.get(root) !== root) root = parent.get(root)!;
    parent.set(k, root);
    return root;
  };
  const labeled = lines.filter((ln) => ln.label != null);
  labeled.forEach((ln) => parent.set(ln.key, ln.key));
  const first = new Map<string, string>();
  for (const ln of labeled)
    for (const node of ln.ends) {
      const slot = `${node}\u0000${ln.label!.text}`;
      const other = first.get(slot);
      if (other == null) first.set(slot, ln.key);
      else parent.set(find(ln.key), find(other));
    }
  const byRoot = new Map<string, Labeled[]>();
  for (const ln of labeled) {
    const root = find(ln.key);
    byRoot.set(root, [...(byRoot.get(root) ?? []), ln]);
  }
  return new Map(
    [...byRoot.values()].map((members) => [
      members.map((m) => m.key).sort()[0],
      members,
    ]),
  );
};

/**
 * place lays out the label of each line. Lines with the same label text that meet at a
 * symbol share it. A group shows each copy a person placed, or when it has none, one
 * copy where best puts it. A copy stays on one part of its line and reads along it. A
 * placed copy keeps the side a person chose, even where something covers it.
 */
export const place = (lines: Labeled[], obstacles: box.Box[]): Placed => {
  const rects: Rect[] = obstacles.map((o) => ({
    left: box.left(o),
    top: box.top(o),
    right: box.right(o),
    bottom: box.bottom(o),
  }));
  for (const ln of lines) {
    const half = ln.width / 2;
    for (let i = 0; i + 1 < ln.points.length; i++) {
      const [p, q] = [ln.points[i], ln.points[i + 1]];
      rects.push({
        left: Math.min(p.x, q.x) - half,
        top: Math.min(p.y, q.y) - half,
        right: Math.max(p.x, q.x) + half,
        bottom: Math.max(p.y, q.y) + half,
      });
    }
  }
  const blocks = indexOf(rects);
  const labels = new Map<string, Label[]>();
  const groups = new Map<string, string>();
  const add = (
    line: Labeled,
    spot: Spot,
    index: number,
    group: string,
    copies: number,
  ) => {
    const type = typeOf(line);
    const { at } = baselineOf(spot, line.width, type);
    const label: Label = {
      text: line.label!.text,
      size: type.size,
      at,
      angle: spot.angle,
      along: spot.along,
      below: spot.below,
      index,
      group,
      copies,
    };
    labels.set(line.key, [...(labels.get(line.key) ?? []), label]);
  };
  for (const [group, members] of groupsOf(lines)) {
    members.forEach((m) => groups.set(m.key, group));
    const placed = members.flatMap((line) =>
      line.label!.positions.map((position, index) => ({ line, position, index })),
    );
    if (placed.length > 0) {
      for (const { line, position, index } of placed) {
        const spot = spotAt(line, position);
        if (spot != null) add(line, spot, index, group, placed.length);
      }
      continue;
    }
    const auto = best(members, blocks);
    if (auto != null) add(auto.line, auto.spot, -1, group, 1);
  }
  return { labels, groups };
};
