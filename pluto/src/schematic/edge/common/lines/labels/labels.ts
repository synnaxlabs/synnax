// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { bounds, type box, xy } from "@synnaxlabs/x";

import { disjoint } from "@/schematic/edge/common/disjoint";
import { Path } from "@/schematic/edge/common/path";
import { rect } from "@/schematic/rect";
import type { text } from "@/text/aether";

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
  /** look is how the text draws. Its color is absent when it takes the line's. */
  look: text.Look;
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

/** Content is the text of a line's label, how it draws, and the stored positions of its
 * copies. */
export interface Content extends Pick<Label, "text" | "look"> {
  positions: schematic.EdgeLabelPosition[];
}

/** Labeled is a drawn line and the label it carries, if any. */
export interface Labeled {
  key: string;
  points: xy.XY[];
  width: number;
  /** ends are the keys of the symbols at the two ends of the line. */
  ends: [string, string];
  /** label is the line's label, if it has one. */
  label?: Content;
}

type WithLabel = Labeled & Required<Pick<Labeled, "label">>;

/** Placed is the labels of each line, and the group of each line that has a label. */
export interface Placed {
  labels: Map<string, Label[]>;
  groups: Map<string, string>;
}

/**
 * alongOf returns where the point of a line nearest p sits, from 0 at the first point
 * of the line to 1 at its last.
 */
export const alongOf = (points: xy.XY[], p: xy.XY): number => {
  const total = Path.lengthOf(points);
  const nearest = Path.nearest(points, p);
  return nearest == null || total === 0 ? 0 : nearest.at / total;
};

/**
 * belowOf returns true when p is on the other side of the part of a line nearest it:
 * below the part, or right of it. A label there sits below the line.
 */
export const belowOf = (points: xy.XY[], p: xy.XY): boolean => {
  const nearest = Path.nearest(points, p);
  if (nearest == null) return false;
  const [a, b] = [points[nearest.part], points[nearest.part + 1]];
  const r = (angleOf(a, b) * Math.PI) / 180;
  return (p.x - a.x) * Math.sin(r) - (p.y - a.y) * Math.cos(r) < 0;
};

/** angleOf returns the angle of text that runs along the part from a to b. Parts run at
 * multiples of 45°, so the angle rounds to a whole degree. */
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
export const spanOf = ({ text, look }: Pick<Label, "text" | "look">): number =>
  text.length * CHAR * look.size;

const typeOf = ({ label }: { label: Pick<Label, "text" | "look"> }): Type => ({
  span: spanOf(label),
  size: label.look.size,
});

/** boxOf returns the box that text fills, where its baseline is centered on at. */
const boxOf = (at: xy.XY, angle: number, { span, size }: Type): rect.Rect => {
  const r = (angle * Math.PI) / 180;
  const [dx, dy] = [Math.cos(r), Math.sin(r)];
  const [ux, uy] = [Math.sin(r), -Math.cos(r)];
  const [ascent, descent] = [ASCENT * size, DESCENT * size];
  const half = span / 2;
  return {
    left: at.x - Math.abs(dx) * half + Math.min(ux * ascent, -ux * descent),
    right: at.x + Math.abs(dx) * half + Math.max(ux * ascent, -ux * descent),
    top: at.y - Math.abs(dy) * half + Math.min(uy * ascent, -uy * descent),
    bottom: at.y + Math.abs(dy) * half + Math.max(uy * ascent, -uy * descent),
  };
};

/** areaOf returns the box that a drawn label fills. */
export const areaOf = (label: Label): rect.Rect =>
  boxOf(label.at, label.angle, typeOf({ label }));

/** baselineOf returns where the baseline of a label at spot sits, and the box the text
 * fills. */
const baselineOf = (
  { center, angle, below }: Spot,
  width: number,
  type: Type,
): { at: xy.XY; area: rect.Rect } => {
  const r = (angle * Math.PI) / 180;
  const [ux, uy] = [Math.sin(r), -Math.cos(r)];
  const [ascent, descent] = [ASCENT * type.size, DESCENT * type.size];
  const lift = below ? -(width / 2 + GAP + ascent) : width / 2 + GAP + descent;
  const at = { x: center.x + ux * lift, y: center.y + uy * lift };
  return { at, area: boxOf(at, angle, type) };
};

/** coveredAt returns how much of a label at spot the blocks cover. It stops once the
 * sum passes limit. */
const coveredAt = (
  spot: Spot,
  width: number,
  type: Type,
  blocks: rect.Cells,
  limit?: number,
): number => blocks.covered(baselineOf(spot, width, type).area, limit);

const clearAt = (spot: Spot, width: number, type: Type, blocks: rect.Cells): boolean =>
  coveredAt(spot, width, type, blocks, 0) === 0;

/** spotAt returns where a copy a person placed sits on a line. The copy stays on one
 * part, clear of its corners when the part has room, and on the side the person chose.
 */
const spotAt = (
  line: WithLabel,
  { along, below }: schematic.EdgeLabelPosition,
): Spot | null => {
  const { points } = line;
  const type = typeOf(line);
  const total = Path.lengthOf(points);
  if (total === 0) return null;
  const target = bounds.clamp(bounds.DECIMAL, along) * total;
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
    const t = len >= 2 * lo ? bounds.clamp([lo, len - lo], target - walked) : len / 2;
    return {
      center: xy.lerp(a, b, t / len),
      angle: angleOf(a, b),
      along: (walked + t) / total,
      below,
    };
  }
  return null;
};

interface Candidate {
  line: WithLabel;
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
  members: WithLabel[],
  blocks: rect.Cells,
): { line: WithLabel; spot: Spot } | null => {
  const candidates: Candidate[] = [];
  for (const line of members) {
    const type = typeOf(line);
    const { span } = type;
    const total = Path.lengthOf(line.points);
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
              center: xy.lerp(a, b, t / len),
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
    const o = coveredAt(c.spot, c.line.width, c.type, blocks, covered);
    if (o < covered) [least, covered] = [c, o];
  }
  return least;
};

/** groupsOf joins lines with the same label text that meet at a symbol, keyed by the
 * least key among them. */
const groupsOf = (lines: Labeled[]): Map<string, WithLabel[]> => {
  const sets = new disjoint.Sets();
  const labeled = lines.filter((ln): ln is WithLabel => ln.label != null);
  const first = new Map<string, string>();
  for (const ln of labeled)
    for (const node of ln.ends) {
      const slot = `${node}\u0000${ln.label.text}`;
      const other = first.get(slot);
      if (other == null) first.set(slot, ln.key);
      else sets.union(ln.key, other);
    }
  const byRoot = new Map<string, WithLabel[]>();
  for (const ln of labeled) {
    const root = sets.find(ln.key);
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
  // Only a label that no person placed looks for room, so most drags need no index.
  let blocks: rect.Cells | null = null;
  const labels = new Map<string, Label[]>();
  const groups = new Map<string, string>();
  const add = (
    line: WithLabel,
    spot: Spot,
    index: number,
    group: string,
    copies: number,
  ) => {
    const type = typeOf(line);
    const { at } = baselineOf(spot, line.width, type);
    const label: Label = {
      text: line.label.text,
      look: line.label.look,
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
      line.label.positions.map((position, index) => ({ line, position, index })),
    );
    if (placed.length > 0) {
      for (const { line, position, index } of placed) {
        const spot = spotAt(line, position);
        if (spot != null) add(line, spot, index, group, placed.length);
      }
      continue;
    }
    blocks ??= new rect.Cells([
      ...obstacles.map((o) => rect.construct(o)),
      ...lines.flatMap(({ points, width }) => rect.ofLine(points, width)),
    ]);
    const auto = best(members, blocks);
    if (auto != null) add(auto.line, auto.spot, -1, group, 1);
  }
  return { labels, groups };
};
