// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { border, dimensions, xy } from "@synnaxlabs/x";

/**
 * clamp scales every corner radius down where two on one side overlap, as CSS does.
 * The radii are in percent of the tank's size.
 */
export const clamp = (r: border.Radius): border.Radius => {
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

/**
 * inset returns the radii in pixels of the edge `by` pixels inside the outer edge of
 * the wall, from radii in percent of the tank's size, as CSS draws the inner edge of a
 * border.
 */
const inset = (
  r: border.Radius,
  dims: dimensions.Dimensions,
  by: number,
): border.Radius => {
  const px = (c: xy.XY): xy.XY => ({
    x: Math.max(0, (c.x / 100) * dims.width - by),
    y: Math.max(0, (c.y / 100) * dims.height - by),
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
 * radii returns the radii of the wall's corners in pixels, measured on the middle of
 * its stroke, from radii in percent of the tank's size.
 */
export const radii = (
  r: border.Radius,
  dims: dimensions.Dimensions,
  strokeWidth: number,
): border.Radius => inset(r, dims, strokeWidth / 2);

const n = (v: number): number => Math.round(v * 100) / 100;

/** corner draws a corner of radii c that ends at x, y. A corner with one radius of zero
 * is a straight line, and one with both of zero is the point it starts from. */
const corner = (c: xy.XY, x: number, y: number): string => {
  if (c.x > 0 && c.y > 0) return `A${n(c.x)},${n(c.y)} 0 0 1 ${n(x)},${n(y)}`;
  if (c.x > 0 || c.y > 0) return `L${n(x)},${n(y)}`;
  return "";
};

/** edge returns the outline `by` pixels inside the outer edge of the wall, clockwise
 * from the end of the top left corner. */
const edge = (r: border.Radius, dims: dimensions.Dimensions, by: number): string => {
  const [left, top, right, bottom] = [by, by, dims.width - by, dims.height - by];
  const {
    topLeft: tl,
    topRight: tr,
    bottomRight: br,
    bottomLeft: bl,
  } = inset(r, dims, by);
  return [
    `M${n(left + tl.x)},${n(top)}`,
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

/**
 * ring returns the wall as a ring between its outer edge and its inner edge, a stroke
 * width inside it, to fill with the even-odd rule. r holds radii in percent of the
 * tank's size. Like a CSS border, the outer edge keeps the full radius at any stroke
 * width.
 */
export const ring = (
  r: border.Radius,
  dims: dimensions.Dimensions,
  strokeWidth: number,
): string => edge(r, dims, 0) + edge(r, dims, strokeWidth);
