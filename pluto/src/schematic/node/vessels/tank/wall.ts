// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type border, type dimensions, type location, xy } from "@synnaxlabs/x";

import { Sketch } from "@/schematic/node/common/sketch";
import { Nozzle } from "@/schematic/node/vessels/nozzle";
import { JACKET_GAP } from "@/schematic/node/vessels/tank/jacket";

/**
 * Corner is a corner of a vessel's outline, in pixels: x is how far it runs along the
 * top or bottom, and y how far it runs along the side. A cone corner is a straight line
 * between its ends, and any other corner is a quarter ellipse.
 */
export interface Corner extends xy.XY {
  cone?: boolean;
}

/** Corners are the four corners of a vessel's outline. */
export interface Corners {
  topLeft: Corner;
  topRight: Corner;
  bottomLeft: Corner;
  bottomRight: Corner;
  vessel?: { corners: Corners; dimensions: dimensions.Dimensions; gap: number };
}

/** KNUCKLE is the radius of the corners of a flat head, in pixels. */
const KNUCKLE = 8;
/** TIP is half the width of the flat at the bottom of a cone, in pixels, so a 10 px
 * pipe drains from it. */
const TIP = 6;
/** CONE is the height of a cone, as a share of half the vessel's width. */
const CONE = 0.9;

/**
 * clamp scales every corner radius down where two on one side overlap, as CSS does.
 * The radii are in percent of the tank's size.
 */
const clamp = (r: border.Radius): border.Radius => {
  const { topLeft: tl, topRight: tr, bottomLeft: bl, bottomRight: br } = r;
  const scale = Math.min(
    1,
    100 / (tl.x + tr.x),
    100 / (bl.x + br.x),
    100 / (tl.y + bl.y),
    100 / (tr.y + br.y),
  );
  const s = (c: xy.XY): xy.XY => ({ x: c.x * scale, y: c.y * scale });
  return { topLeft: s(tl), topRight: s(tr), bottomLeft: s(bl), bottomRight: s(br) };
};

/** rounded returns the corners that radii in percent of the tank's size draw. */
const rounded = (r: border.Radius, dims: dimensions.Dimensions): Corners => {
  const px = (c: xy.XY): Corner => ({
    x: (c.x / 100) * dims.width,
    y: (c.y / 100) * dims.height,
  });
  const { topLeft, topRight, bottomLeft, bottomRight } = clamp(r);
  return {
    topLeft: px(topLeft),
    topRight: px(topRight),
    bottomLeft: px(bottomLeft),
    bottomRight: px(bottomRight),
  };
};

/**
 * head returns the corner where a head of a vessel with the given half width meets its
 * shell, with x across the head and y into the vessel.
 */
const head = (heads: schematic.VesselHeads, half: number): Corner => {
  if (heads === "flat") return { x: Math.min(KNUCKLE, half), y: KNUCKLE };
  if (heads === "round") return { x: half, y: half };
  return { x: half, y: half / 2 };
};

/** fit scales the depth of two heads down until both fit along a length. */
const fit = (a: Corner, b: Corner, length: number): [Corner, Corner] => {
  const scale = Math.min(1, length / (a.y + b.y));
  return [
    { ...a, y: a.y * scale },
    { ...b, y: b.y * scale },
  ];
};

/** Outline is what sets the outline of a vessel. */
export interface Outline {
  jacketCoverage?: number;
  shape?: schematic.VesselShape;
  heads?: schematic.VesselHeads;
  /** borderRadius holds the corners, in percent of the size, of a vessel with no
   * heads. */
  borderRadius: border.Radius;
}

/**
 * corners returns the corners of a vessel's outer edge. A sphere fills its box. A
 * vessel with heads draws them on its ends: at the top and bottom when it stands, and
 * at the left and right when it lies down, where a cone draws as dished heads. A vessel
 * with no heads draws its border radius, as CSS does.
 */
export const corners = (
  dims: dimensions.Dimensions,
  { shape, heads, borderRadius, jacketCoverage }: Outline,
): Corners => {
  const { width, height } = dims;
  if (jacketCoverage != null) {
    const gap = Math.min(JACKET_GAP, (width - 1) / 2, height - 1);
    const dimensions = {
      width: width - 2 * gap,
      height: ((height - gap) * 100) / jacketCoverage,
    };
    const inner = corners(dimensions, { shape, heads, borderRadius });
    const offset = (c: Corner): Corner => ({
      x: c.x + gap,
      y: Math.min(c.y + gap, height),
      cone: c.cone,
    });
    return {
      topLeft: xy.ZERO,
      topRight: xy.ZERO,
      bottomLeft: offset(inner.bottomLeft),
      bottomRight: offset(inner.bottomRight),
      vessel: { corners: inner, dimensions, gap },
    };
  }
  if (shape === "sphere") {
    const c = { x: width / 2, y: height / 2 };
    return { topLeft: c, topRight: c, bottomLeft: c, bottomRight: c };
  }
  if (heads == null) return rounded(borderRadius, dims);
  if (shape === "horizontal") {
    const end = head(heads === "cone" ? "dished" : heads, height / 2);
    const [left, right] = fit(end, end, width).map(xy.swap);
    return { topLeft: left, bottomLeft: left, topRight: right, bottomRight: right };
  }
  const half = width / 2;
  const cone: Corner = { x: Math.max(0, half - TIP), y: CONE * half, cone: true };
  const [top, bottom] = fit(
    head(heads, half),
    heads === "cone" ? cone : head(heads, half),
    height,
  );
  return { topLeft: top, topRight: top, bottomLeft: bottom, bottomRight: bottom };
};

/**
 * shrink returns the corner `by` pixels inside c. An ellipse shrinks by `by` along both
 * of its runs, as CSS draws the inner edge of a border, and a cone moves `by` square to
 * itself, so the wall keeps its width along it.
 */
const shrink = (c: Corner, by: number): Corner => {
  if (!c.cone || c.x <= 0 || c.y <= 0)
    return { ...c, x: Math.max(0, c.x - by), y: Math.max(0, c.y - by) };
  const out = by * Math.hypot(1 / c.x, 1 / c.y);
  return {
    cone: true,
    x: Math.max(0, c.x * (1 + out - by / c.y) - by),
    y: Math.max(0, c.y * (1 + out - by / c.x) - by),
  };
};

/** inset returns the corners of the edge `by` pixels inside the outer edge c. */
export const inset = (c: Corners, by: number): Corners => ({
  topLeft: shrink(c.topLeft, by),
  topRight: shrink(c.topRight, by),
  bottomLeft: shrink(c.bottomLeft, by),
  bottomRight: shrink(c.bottomRight, by),
});

/**
 * depth returns how far a corner's curve sits inside the edge of the box, at t pixels
 * from the box's corner along the corner's x run.
 */
export const depth = ({ x, y, cone }: Corner, t: number): number => {
  if (x <= 0 || y <= 0 || t >= x) return 0;
  const u = (x - t) / x;
  if (cone) return y * Math.min(1, u);
  return y * (1 - Math.sqrt(Math.max(0, 1 - u * u)));
};

const { round: n } = Sketch;

/** corner draws a corner c that ends at x, y. A corner with one run of zero is a
 * straight line, and one with both of zero is the point it starts from. */
const corner = (c: Corner, x: number, y: number, sweep = 1): string => {
  if (c.x > 0 && c.y > 0 && c.cone !== true)
    return `A${n(c.x)},${n(c.y)} 0 0 ${sweep} ${n(x)},${n(y)}`;
  if (c.x > 0 || c.y > 0) return `L${n(x)},${n(y)}`;
  return "";
};

// The jacket shares the vessel wall. Traverse it in reverse from the left lip to
// the right, including the partial arc when a lip meets a curved head.
const inside = (
  vessel: NonNullable<Corners["vessel"]>,
  height: number,
  by: number,
  from: number,
): string => {
  // The vessel paints over the jacket. Meet it at the same inset within its wall
  // so independently rounded fill and wall coordinates cannot leave a hairline gap.
  const { corners, dimensions, gap } = vessel;
  const overlap = Math.min(by, dimensions.width / 2, dimensions.height / 2);
  const c = inset(corners, overlap);
  const dims = {
    width: dimensions.width - 2 * overlap,
    height: dimensions.height - 2 * overlap,
  };
  const { topLeft: tl, topRight: tr, bottomLeft: bl, bottomRight: br } = c;
  const left = gap + overlap - from;
  const right = left + dims.width;
  const bottom = height - gap - overlap - from;
  const start = bottom - dims.height;
  const y = by - from - start;
  const x0 = left + sag(dims, c, "left", y);
  const x1 = right - sag(dims, c, "right", y);
  const top = by - from;
  return [
    `H${n(x0)}`,
    y < tl.y ? corner(tl, left, start + tl.y, 0) : "",
    y < dims.height - bl.y ? `V${n(bottom - bl.y)}` : "",
    corner(bl, left + bl.x, bottom, 0),
    `H${n(right - br.x)}`,
    y < dims.height - br.y
      ? corner(br, right, bottom - br.y, 0)
      : corner(br, x1, top, 0),
    y < dims.height - br.y ? `V${n(Math.max(top, start + tr.y))}` : "",
    y < tr.y ? corner(tr, x1, top, 0) : "",
  ].join("");
};

/**
 * edge returns the outline `by` pixels inside the outer edge c of the wall, clockwise
 * from the end of the top left corner, with the point `from`, `from` at its origin.
 */
const edge = (
  c: Corners,
  dims: dimensions.Dimensions,
  by: number,
  from: number = 0,
): string => {
  const [left, top] = [by - from, by - from];
  const [right, bottom] = [dims.width - by - from, dims.height - by - from];
  const { topLeft: tl, topRight: tr, bottomRight: br, bottomLeft: bl } = inset(c, by);
  return [
    `M${n(left + tl.x)},${n(top)}`,
    c.vessel == null ? "" : inside(c.vessel, dims.height, by, from),
    `H${n(right - tr.x)}`,
    corner(tr, right, top + tr.y),
    `V${n(bottom - br.y)}`,
    corner(br, right - br.x, bottom),
    `H${n(left + bl.x)}`,
    corner(bl, left, bottom - bl.y),
    `V${n(top + tl.y)}`,
    corner(tl, left + tl.x, top),
    "Z",
  ].join("");
};

/** body returns the outer edge of the wall, which the tank's fill and tint fill. */
export const body = (c: Corners, dims: dimensions.Dimensions): string =>
  edge(c, dims, 0);

/**
 * contents returns the middle of the wall, where what the tank holds ends and where its
 * pipes stop.
 */
export const contents = (
  c: Corners,
  dims: dimensions.Dimensions,
  strokeWidth: number,
): string => edge(c, dims, strokeWidth / 2);

/**
 * level returns the middle of the wall, which the level fills up to, from the corner of
 * the box half the stroke inside the tank.
 */
export const level = (
  c: Corners,
  dims: dimensions.Dimensions,
  strokeWidth: number,
): string => edge(c, dims, strokeWidth / 2, strokeWidth / 2);

/** isFlat returns true for the top and the bottom, which run across the vessel. */
export const isFlat = (side: location.Outer): boolean =>
  side === "top" || side === "bottom";

/**
 * ends returns the two corners at the ends of side, each with its run along the side
 * as x and its run into the vessel as y: the top or left corner first.
 */
const ends = (c: Corners, side: location.Outer): [Corner, Corner] => {
  const { topLeft: tl, topRight: tr, bottomLeft: bl, bottomRight: br } = c;
  const pair = { top: [tl, tr], bottom: [bl, br], left: [tl, bl], right: [tr, br] }[
    side
  ];
  if (isFlat(side)) return [pair[0], pair[1]];
  const [first, last] = pair.map((k) => ({ ...xy.swap(k), cone: k.cone }));
  return [first, last];
};

/** length returns how far side runs, from the top or left end of the box. */
export const length = (dims: dimensions.Dimensions, side: location.Outer): number =>
  isFlat(side) ? dims.width : dims.height;

/**
 * sag returns how far inside the edge of its box the outline c sits on side, at along
 * pixels from the top or left end of that side.
 */
export const sag = (
  dims: dimensions.Dimensions,
  c: Corners,
  side: location.Outer,
  along: number,
): number => {
  const [first, last] = ends(c, side);
  return Math.max(depth(first, along), depth(last, length(dims, side) - along));
};

/**
 * onWall returns the point of the outline c on side at along pixels from the top or
 * left end of that side, in pixels from the box's top left.
 */
export const onWall = (
  dims: dimensions.Dimensions,
  c: Corners,
  side: location.Outer,
  along: number,
): xy.XY => {
  const inward = sag(dims, c, side, along);
  switch (side) {
    case "top":
      return { x: along, y: inward };
    case "bottom":
      return { x: along, y: dims.height - inward };
    case "left":
      return { x: inward, y: along };
    case "right":
      return { x: dims.width - inward, y: along };
  }
};

/**
 * frame returns where a pipe that leaves the wall on side meets the wall, at the
 * point along that side, and how far the side runs each way from it. c holds the
 * corners of the middle of the wall.
 */
export const frame = (
  dims: dimensions.Dimensions,
  c: Corners,
  strokeWidth: number,
  side: location.Outer,
  along: number,
): Nozzle.Frame => {
  const h = strokeWidth / 2;
  const flat = isFlat(side);
  const [lo, hi] = flat ? [h, dims.width - h] : [h, dims.height - h];
  const [first, last] = ends(c, side);
  // dip is how far into the tank the wall sits at t along the side.
  const dip = (t: number): number =>
    Math.max(depth(first, t - lo), depth(last, hi - t));
  const inward = side === "top" || side === "left" ? 1 : -1;
  const base = { top: h, left: h, bottom: dims.height - h, right: dims.width - h }[
    side
  ];
  const at = base + inward * dip(along);
  return Nozzle.frame(
    flat ? { x: along, y: at } : { x: at, y: along },
    side,
    (s) => dip(along) - dip(along + s),
    [along - lo, hi - along],
  );
};

/**
 * ring returns the wall as a ring between its outer edge c and its inner edge, a
 * stroke width inside it, to fill with the even-odd rule. Like a CSS border, the outer
 * edge keeps its full corners at any stroke width.
 */
export const ring = (
  c: Corners,
  dims: dimensions.Dimensions,
  strokeWidth: number,
): string => edge(c, dims, 0) + edge(c, dims, strokeWidth);

/** cssRadius returns the CSS border radius that draws the corners c. */
export const cssRadius = ({
  topLeft: tl,
  topRight: tr,
  bottomRight: br,
  bottomLeft: bl,
}: Corners): string =>
  `${n(tl.x)}px ${n(tr.x)}px ${n(br.x)}px ${n(bl.x)}px / ` +
  `${n(tl.y)}px ${n(tr.y)}px ${n(br.y)}px ${n(bl.y)}px`;
