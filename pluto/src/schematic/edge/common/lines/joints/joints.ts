// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

import type { Crossings } from "@/schematic/edge/common/lines/crossings";
import { Path } from "@/schematic/edge/common/path";
import { rect } from "@/schematic/rect";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;

/** FILLET is the radius of the inside corners where a branch meets its main. */
const FILLET = 3;

/** TAPER is the length over which a line narrows to meet a thinner line. */
const TAPER = 6;

/** OVERLAP is how far one of two ends that meet runs on under the other, so no seam
 * shows between them. */
const OVERLAP = 1;

/** Tube is the drawn center line of one tubular line and its sizes. */
export interface Tube {
  key: string;
  points: xy.XY[];
  /** width is the full width the line draws, its jacket included. */
  width: number;
  /** inner is the width of the tube inside the line's jacket. It equals width for a
   * line with no jacket. */
  inner: number;
  /** radius is the radius of the line's corners on its center line. */
  radius: number;
}

/** Bend is the part of a corner that a line draws where one other line meets it. */
export interface Bend {
  /** toward is the direction the other line leaves the corner. */
  toward: xy.XY;
  /** radius is the radius of the corner on the center line. Both lines use it. */
  radius: number;
  /** share is how much of the corner the line draws. Two lines of one size draw half
   * each. At a size step, the wide line draws all of it, and the thin line draws none
   * and starts where the corner ends. */
  share: "half" | "whole" | "none";
}

/** End is how one end of a line meets the lines that end at the same point. */
export interface End {
  /** bend is the part of a corner the end draws where one other line meets it at an
   * angle. */
  bend?: Bend;
  /** overlap is how far the end runs on past its point, under the line it meets. */
  overlap: number;
  /** stop is how far from its point the end's tint starts: at the edge of the bore of
   * the main it joins, so its medium never tints the main. */
  stop: number;
  /** reach is how far from its point the end's own taper reaches. */
  reach: number;
}

/** Shape is a piece a line draws where it meets other lines: the fillet of an inside
 * corner, or the taper where it meets a wider line. */
export interface Shape {
  /** wall is the outline filled in the line's color. */
  wall: string;
  /** bore is the outline filled with the ground of a bore, and with the line's tint. */
  bore: string;
  /** jacket is true for a shape of the jackets of two jacketed lines. */
  jacket: boolean;
}

/** Joint is what one line draws where it meets other lines. */
export interface Joint {
  /** ends are how the line's first and last ends meet other lines. */
  ends: [End, End];
  /** shapes are the fillets and tapers the line draws. */
  shapes: Shape[];
}

/** Arm is one line that leaves a point where lines meet. */
interface Arm {
  tube: Tube;
  /** order is the place of the tube in the input. Lines draw in this order. */
  order: number;
  end: 0 | 1;
  /** u is the direction the arm leaves the point. */
  u: xy.XY;
  /** len is the length of the arm's first segment. */
  len: number;
  /** room is how far the arm runs straight before its first corner starts to curve. */
  room: number;
  /** half is half the arm's full width at the point. */
  half: number;
  /** inner is half the width of the arm's tube at the point. */
  inner: number;
}

const keyOf = (p: xy.XY): string => `${Math.round(p.x * 2)},${Math.round(p.y * 2)}`;

const round = (n: number): number => Math.round(n * 1000) / 1000;

const pt = (p: xy.XY): string => `${round(p.x)},${round(p.y)}`;

const cross = (a: xy.XY, b: xy.XY): number => a.x * b.y - a.y * b.x;

/** jacketed is true when either arm has a jacket at the point. Where one does, the
 * outer sizes meet as jackets, and the tubes inside meet as tubes. */
const jacketed = (a: Arm, b: Arm): boolean => a.inner < a.half || b.inner < b.half;

/** away returns how a line leaves one of its ends, and how much of the segment there
 * runs straight before a corner of the given radius curves, or null when every point is
 * the same. */
const away = (
  points: xy.XY[],
  end: 0 | 1,
  radius: number,
): (Path.Leave & { room: number }) | null => {
  const first = end === 0;
  const leaves = Path.leave(points, first);
  if (leaves == null) return null;
  const { len, next } = leaves;
  const rest = first ? points.slice(next) : points.slice(0, next + 1);
  const after = Path.leave(rest, first);
  const room = after == null ? len : len - Math.min(radius, len / 2, after.len / 2);
  return { ...leaves, room };
};

/**
 * fillet rounds the inside corner between arms a and b, which leave at at a right
 * angle with walls wa and wb out from their center lines. It returns null when an arm
 * is too short to hold a fillet.
 */
const fillet = (
  at: xy.XY,
  a: Arm,
  b: Arm,
  wa: number,
  wb: number,
  jacket: boolean,
): Shape | null => {
  const c = WALL / 2;
  const r = Math.min(FILLET, a.len - (wb - c), b.len - (wa - c));
  if (r < 1) return null;
  const p = (x: number, y: number): string =>
    pt(xy.translate(at, xy.scale(a.u, x), xy.scale(b.u, y)));
  const sweep = cross(a.u, b.u) > 0 ? 0 : 1;
  const [ox, oy] = [wb - c + r, wa - c + r];
  const [outer, inner] = [round(r + c), round(r - c)];
  const [x, y] = [wb - WALL, wa - WALL];
  return {
    wall:
      `M${p(ox, wa - 2 * c)}A${outer},${outer} 0 0 ${sweep} ${p(wb - 2 * c, oy)}` +
      `L${p(wb, oy)}A${inner},${inner} 0 0 ${1 - sweep} ${p(ox, wa)}Z`,
    // Overlap the two bores by half a wall so antialiasing leaves no seam.
    bore:
      `M${p(x - c, y - c)}L${p(ox, y - c)}L${p(ox, y)}` +
      `A${outer},${outer} 0 0 ${sweep} ${p(x, oy)}L${p(x - c, oy)}Z`,
    jacket,
  };
};

/**
 * span returns where a taper on arm starts and ends, out from the point it leaves: it
 * holds the wide size out to hold, then narrows over TAPER. Past a corner the arm turns
 * away, so the taper ends where the corner curves.
 */
const span = (arm: Arm, hold: number): [number, number] => {
  const from = Math.min(hold, arm.room);
  return [from, Math.max(from, Math.min(from + TAPER, arm.room))];
};

/**
 * taper keeps arm at the half width wide out to hold, past the fillets of any branch
 * at the point, then narrows it to the half width thin over TAPER.
 */
const taper = (
  at: xy.XY,
  arm: Arm,
  wide: number,
  thin: number,
  hold: number,
  jacket: boolean,
): Shape => {
  const [from, to] = span(arm, hold);
  const n = { x: -arm.u.y, y: arm.u.x };
  const poly = (corners: Array<[number, number]>): string =>
    `M${corners
      .map(([x, y]) => pt(xy.translate(at, xy.scale(arm.u, x), xy.scale(n, y))))
      .join("L")}Z`;
  const [w, o] = [WALL, OVERLAP];
  return {
    wall: poly([
      [-o / 2, -wide],
      [from, -wide],
      [to, -thin],
      [to, thin],
      [from, wide],
      [-o / 2, wide],
    ]),
    bore: poly([
      [-o, w - wide],
      [from, w - wide],
      [to + o / 2, w - thin],
      [to + o / 2, thin - w],
      [from, wide - w],
      [-o, wide - w],
    ]),
    jacket,
  };
};

type JointOf = (key: string) => Joint;

const endOf = (jointOf: JointOf, a: Arm): End => jointOf(a.tube.key).ends[a.end];

const sameSize = (a: Arm, b: Arm): boolean => a.half === b.half && a.inner === b.inner;

/** bySize returns the wider arm, then the thinner one. */
const bySize = (a: Arm, b: Arm): [Arm, Arm] =>
  a.half > b.half || (a.half === b.half && a.inner > b.inner) ? [a, b] : [b, a];

/** step tapers the thin arm from the wide arm's size. The taper starts from out along
 * the arm from at, which sits offset out from the arm's point. */
const step = (
  at: xy.XY,
  wide: Arm,
  thin: Arm,
  from: number,
  jointOf: JointOf,
  offset: number = 0,
): void => {
  const jacket = jacketed(wide, thin);
  const { shapes } = jointOf(thin.tube.key);
  shapes.push(taper(at, thin, wide.half, thin.half, from, jacket));
  if (jacket && wide.inner !== thin.inner)
    shapes.push(taper(at, thin, wide.inner, thin.inner, from, false));
  const end = endOf(jointOf, thin);
  end.reach = Math.max(end.reach, offset + span(thin, from)[1]);
};

/**
 * straight joins two arms that meet head on. Ends of one size overlap. At a step, the
 * thin arm tapers from the wide arm's size, clear of the fillets of the branches
 * among others.
 */
const straight = (at: xy.XY, a: Arm, b: Arm, others: Arm[], jointOf: JointOf): void => {
  if (sameSize(a, b)) {
    // The line drawn first runs under the other, so the later line keeps its color
    // up to the point.
    endOf(jointOf, a.order <= b.order ? a : b).overlap = OVERLAP;
    return;
  }
  const [wide, thin] = bySize(a, b);
  const from = Math.max(0, ...others.map((o) => o.half - WALL / 2 + FILLET));
  step(at, wide, thin, from, jointOf);
  // The taper holds the thin arm at the wide size past the fillets.
  thin.half = wide.half;
  thin.inner = wide.inner;
};

/**
 * bend gives two arms that meet at an angle one corner. Arms of one size draw half of
 * it each. At a step, the wide arm draws all of it, and the thin arm tapers from the
 * wide size where the corner ends.
 */
const bend = (at: xy.XY, a: Arm, b: Arm, jointOf: JointOf): void => {
  const radius = Math.min(Math.max(a.tube.radius, b.tube.radius), a.len / 2, b.len / 2);
  if (sameSize(a, b)) {
    endOf(jointOf, a).bend = { toward: b.u, radius, share: "half" };
    endOf(jointOf, b).bend = { toward: a.u, radius, share: "half" };
    endOf(jointOf, a.order <= b.order ? a : b).overlap = OVERLAP;
    return;
  }
  const [wide, thin] = bySize(a, b);
  endOf(jointOf, wide).bend = { toward: thin.u, radius, share: "whole" };
  endOf(jointOf, thin).bend = { toward: wide.u, radius, share: "none" };
  const end = xy.translate(at, xy.scale(thin.u, radius));
  step(
    end,
    wide,
    { ...thin, len: thin.len - radius, room: thin.room - radius },
    0,
    jointOf,
    radius,
  );
};

const headOn = (a: Arm, b: Arm): boolean => xy.dot(a.u, b.u) < -0.99;

/**
 * mainOf returns the main of a tee or cross: the pair of arms that meet head on. At a
 * cross it is the wider pair, then the more level one.
 */
const mainOf = (arms: Arm[]): [Arm, Arm] | null => {
  const size = ([a, b]: [Arm, Arm]): number => Math.max(a.half, b.half);
  const steep = ([a]: [Arm, Arm]): number => Math.abs(a.u.y);
  let main: [Arm, Arm] | null = null;
  for (let i = 0; i < arms.length; i++)
    for (let j = i + 1; j < arms.length; j++) {
      const pair: [Arm, Arm] = [arms[i], arms[j]];
      if (!headOn(arms[i], arms[j])) continue;
      if (
        main == null ||
        size(pair) > size(main) ||
        (size(pair) === size(main) && steep(pair) < steep(main))
      )
        main = pair;
    }
  return main;
};

/** join decides what each arm at one point draws. */
const join = (at: xy.XY, arms: Arm[], jointOf: JointOf): void => {
  if (arms.length === 2) {
    const [a, b] = arms;
    const d = xy.dot(a.u, b.u);
    // Two arms that leave the same way lie on each other and need nothing.
    if (d < -0.99) straight(at, a, b, [], jointOf);
    else if (d < 0.99) bend(at, a, b, jointOf);
    return;
  }
  const main = mainOf(arms);
  if (main != null) {
    const branches = arms.filter((a) => !main.includes(a));
    straight(at, main[0], main[1], branches, jointOf);
    const reach = Math.min(main[0].inner, main[1].inner) - WALL;
    for (const b of branches) endOf(jointOf, b).stop = Math.min(reach, b.len);
  }
  const sorted = [...arms].sort(
    (p, q) => Math.atan2(p.u.y, p.u.x) - Math.atan2(q.u.y, q.u.x),
  );
  for (let i = 0; i < sorted.length; i++) {
    const a = sorted[i];
    const b = sorted[(i + 1) % sorted.length];
    if (a.tube === b.tube || Math.abs(xy.dot(a.u, b.u)) > 0.01) continue;
    // A corner takes the color of its branch.
    const { shapes } = jointOf((main?.includes(a) === true ? b : a).tube.key);
    const jacket = jacketed(a, b);
    const outer = fillet(at, a, b, a.half, b.half, jacket);
    if (outer != null) shapes.push(outer);
    if (!jacket) continue;
    const inner = fillet(at, a, b, a.inner, b.inner, false);
    if (inner != null) shapes.push(inner);
  }
};

export const createJoint = (): Joint => ({
  ends: [
    { overlap: 0, stop: 0, reach: 0 },
    { overlap: 0, stop: 0, reach: 0 },
  ],
  shapes: [],
});

/**
 * meet finds the points where two or more tubes end, and returns what each tube that
 * ends at one draws there. At a tee or cross, the main is the pair of arms that meet
 * head on, each inside corner rounds with a fillet in the branch's color, and the
 * branch's tint stops at the main's bore. Two tubes that meet at an angle draw one
 * bend, two that meet head on in one size overlap, and at a size step the thin tube
 * tapers from the wide one.
 */
export const meet = (tubes: Tube[]): Map<string, Joint> => {
  const points = new Map<string, { at: xy.XY; arms: Arm[] }>();
  tubes.forEach((tube, order) => {
    for (const end of [0, 1] as const) {
      const leaves = away(tube.points, end, tube.radius);
      if (leaves == null) continue;
      const { at, u, len, room } = leaves;
      const k = keyOf(at);
      const point = points.get(k) ?? { at, arms: [] };
      point.arms.push({
        tube,
        order,
        end,
        u,
        len,
        room,
        half: tube.width / 2,
        inner: tube.inner / 2,
      });
      points.set(k, point);
    }
  });
  const joints = new Map<string, Joint>();
  const jointOf = (key: string): Joint => {
    let joint = joints.get(key);
    if (joint == null) {
      joint = createJoint();
      joints.set(key, joint);
    }
    return joint;
  };
  for (const { at, arms } of points.values())
    if (arms.length > 1) join(at, arms, jointOf);
  return joints;
};

/** corner returns the part of a bend that an end draws, up to where the line runs
 * straight. first is true for the line's first end. */
const corner = (
  at: xy.XY,
  u: xy.XY,
  { bend, overlap }: End,
  first: boolean,
): string => {
  if (bend == null || bend.share === "none") return "";
  const { toward, radius: r } = bend;
  const flat = xy.translate(at, xy.scale(u, r));
  if (bend.share === "whole") {
    const far = pt(xy.translate(at, xy.scale(toward, r)));
    return first ? `M${far}Q${pt(at)} ${pt(flat)}` : `Q${pt(at)} ${far}`;
  }
  const control = xy.translate(at, xy.scale(u, r / 2));
  const middle = xy.translate(at, xy.scale(xy.translate(u, toward), r / 4));
  const past =
    overlap === 0
      ? ""
      : pt(
          xy.translate(
            middle,
            xy.scale(xy.normalize(xy.sub(middle, control)), overlap),
          ),
        );
  const curve = `Q${pt(control)} ${pt(first ? flat : middle)}`;
  if (first)
    return past === "" ? `M${pt(middle)}${curve}` : `M${past}L${pt(middle)}${curve}`;
  return past === "" ? curve : `${curve}L${past}`;
};

/**
 * centerline returns the path of a line's center, rounded at its corners. Each end
 * draws its part of a bend, or runs on past its point by its overlap. With tint true,
 * an end with a stop starts there instead, so the path holds the line's tint.
 */
export const centerline = (
  points: xy.XY[],
  radius: number,
  ends?: [End, End],
  tint: boolean = false,
): string => {
  if (ends == null) return Path.rounded(points, radius);
  const head = Path.leave(points, true);
  const tail = Path.leave(points, false);
  if (head == null || tail == null) return Path.rounded(points, radius);
  const trim = ({ bend, overlap, stop }: End): number => {
    if (bend != null) return bend.radius;
    if (tint && stop > 0) return stop;
    return -overlap;
  };
  const body = Path.rounded(points, radius, [trim(ends[0]), trim(ends[1])]);
  return (
    corner(head.at, head.u, ends[0], true) +
    body +
    corner(tail.at, tail.u, ends[1], false)
  );
};

const nearest = (points: xy.XY[], at: xy.XY): { u: xy.XY; d: number } => {
  let best = { u: { x: 1, y: 0 }, d: Infinity };
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1];
    const b = points[i];
    const len = xy.distance(a, b);
    if (len === 0) continue;
    const u = xy.scale(xy.sub(b, a), 1 / len);
    const s = Math.max(0, Math.min(len, xy.dot(xy.sub(at, a), u)));
    const d = xy.distance(at, xy.translate(a, xy.scale(u, s)));
    if (d < best.d) best = { u, d };
  }
  return best;
};

/** GAP is the clear space on each side of a line where it bridges another. */
export const GAP = 3;

/**
 * bridge returns the corners of the patch where `over` passes over another line. The
 * patch cuts the other line, `GAP` clear of each side of `over`, and holds only `over`
 * inside it. Its sides run along both lines, so it fits a crossing at any angle.
 * `reach` lengthens it along `over`, at each end.
 */
export const bridge = (
  over: Pick<Tube, "points" | "width">,
  { at, under, direction }: Crossings.Bridge,
  reach = 0,
): xy.XY[] => {
  const { u } = nearest(over.points, at);
  const n = { x: -u.y, y: u.x };
  // m points across the line passed over, on the side u points to, so every patch winds
  // the same way.
  const across = { x: -direction.y, y: direction.x };
  const m = xy.dot(across, u) < 0 ? xy.scale(across, -1) : across;
  const a = under / 2 + 1 + reach;
  const b = over.width / 2 + GAP;
  const c = (sa: number, sb: number): xy.XY => {
    const along = (sa * a - sb * b * xy.dot(m, n)) / xy.dot(m, u);
    return xy.translate(at, xy.scale(u, along), xy.scale(n, sb * b));
  };
  return [c(-1, -1), c(1, -1), c(1, 1), c(-1, 1)];
};

/** AREA is the area under which two patches touch and do not overlap. */
const AREA = 1e-6;

/** split cuts a convex patch along the line through a and b, and returns the part on
 * the inner side of a patch that winds from a to b, then the other part. */
const split = (patch: xy.XY[], a: xy.XY, b: xy.XY): [xy.XY[], xy.XY[]] => {
  const inner: xy.XY[] = [];
  const outer: xy.XY[] = [];
  const edge = xy.sub(b, a);
  const side = (p: xy.XY): number => {
    const area = cross(edge, xy.sub(p, a));
    return Math.abs(area) < AREA ? 0 : area;
  };
  patch.forEach((p, i) => {
    const q = patch[(i + 1) % patch.length];
    const [s, t] = [side(p), side(q)];
    if (s >= 0) inner.push(p);
    if (s <= 0) outer.push(p);
    if (s * t >= 0) return;
    const at = xy.translate(p, xy.scale(xy.sub(q, p), s / (s - t)));
    inner.push(at);
    outer.push(at);
  });
  return [inner, outer];
};

/** without returns the parts of a convex patch that lie outside another one. */
const without = (patch: xy.XY[], other: xy.XY[]): xy.XY[][] => {
  const parts: xy.XY[][] = [];
  let rest = patch;
  for (const [i, a] of other.entries()) {
    const [inner, outer] = split(rest, a, other[(i + 1) % other.length]);
    if (inner.length < 3) return [patch];
    if (outer.length > 2) parts.push(outer);
    rest = inner;
  }
  return parts;
};

/**
 * cover returns path data that covers all the patches of {@link bridge} and no point
 * twice, so patches that overlap stay open when an even-odd path cuts them out.
 */
export const cover = (patches: xy.XY[][]): string => {
  const parts: { corners: xy.XY[]; bounds: rect.Rect }[] = [];
  for (const patch of patches) {
    const own = rect.bounds(patch);
    let left = [patch];
    // Most patches lie apart, so only those whose bounds meet take the full test.
    for (const { corners, bounds } of parts)
      if (rect.overlaps(own, bounds)) left = left.flatMap((l) => without(l, corners));
    for (const corners of left) parts.push({ corners, bounds: rect.bounds(corners) });
  }
  return parts
    .map(({ corners }) => `M${corners.map(({ x, y }) => `${x},${y}`).join("L")}Z`)
    .join("");
};
