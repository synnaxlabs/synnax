// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { location } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";

type Point = [x: number, y: number];

const n = (v: number): number => Math.round(v * 100) / 100;

/** rounded is a rectangle centered on (cx, cy), with corners of radius r. */
export const rounded = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  r: number,
): string => {
  const [x0, x1, y0, y1] = [cx - w / 2, cx + w / 2, cy - h / 2, cy + h / 2];
  if (r <= 0) return `M${n(x0)} ${n(y0)}H${n(x1)}V${n(y1)}H${n(x0)}Z`;
  const a = `A${n(r)} ${n(r)} 0 0 1`;
  return (
    `M${n(x0 + r)} ${n(y0)}H${n(x1 - r)}${a} ${n(x1)} ${n(y0 + r)}V${n(y1 - r)}` +
    `${a} ${n(x1 - r)} ${n(y1)}H${n(x0 + r)}${a} ${n(x0)} ${n(y1 - r)}V${n(y0 + r)}` +
    `${a} ${n(x0 + r)} ${n(y0)}Z`
  );
};

export interface StrokeOptions {
  cap?: "round" | "butt";
  className?: string;
  /** extra holds more attributes, each with a leading space. */
  extra?: string;
}

/** stroke draws d in the color c, w wide. */
export const stroke = (
  d: string,
  c: string,
  w: number,
  { cap = "round", className, extra = "" }: StrokeOptions = {},
): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="none" ` +
  `stroke="${c}" stroke-width="${n(w)}" stroke-linecap="${cap}" ` +
  `stroke-linejoin="round"${extra} />`;

/** fill fills d in the color c. extra holds more attributes, each with a leading
 * space. */
export const fill = (d: string, c: string, className?: string, extra = ""): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="${c}" ` +
  `stroke="none"${extra} />`;

/** group wraps body in a group with attrs, each with a leading space. */
export const group = (attrs: string, body: string): string => `<g${attrs}>${body}</g>`;

/** Steel paints a solid part: its fill, its edge, and the line on its lit edge. */
export interface Steel {
  fill: string;
  edge: string;
  lit?: string;
}

/** STEEL paints a part in front, in the grays that a vessel's supports take. */
export const STEEL: Required<Steel> = {
  fill: "var(--pluto-gray-l4)",
  edge: "var(--pluto-gray-l6)",
  lit: "var(--pluto-gray-l8)",
};

/** Shape is the outline of a solid part, and the line along its lit edge. */
export interface Shape {
  d: string;
  lit?: string;
}

/** plate is a rectangle with its top left at (x, y) and corners of radius r, whose lit
 * edge is its top. */
export const plate = (
  x: number,
  y: number,
  w: number,
  h: number,
  r: number = 1,
): Shape => ({
  d: rounded(x + w / 2, y + h / 2, w, h, Math.min(r, h / 2, w / 2)),
  lit: `M${n(x + 1.2)} ${n(y + 0.6)}H${n(x + w - 1.2)}`,
});

/**
 * paint fills each shape in look and edges it, then draws their lit edges. The shapes
 * share one path for their fills and one for their lit edges, so they must not
 * overlap.
 */
export const paint = (look: Steel, ...shapes: Shape[]): string => {
  const d = shapes.map((s) => s.d).join("");
  const filled =
    `<path d="${d}" fill="${look.fill}" stroke="${look.edge}" stroke-width="1" ` +
    `stroke-linejoin="round" />`;
  const lit = shapes.flatMap((s) => (s.lit == null ? [] : [s.lit])).join("");
  if (look.lit == null || lit === "") return filled;
  return filled + stroke(lit, look.lit, 1);
};

/** Box bounds a drawing and half its strokes. */
export interface Box {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

/** Handle places where a line meets a body, and the side the line leaves from. */
export type Handle = [key: string, side: location.Outer, at: Point];

/** Sketch is a body drawn in pixels, around the point where it meets its line or its
 * base. */
export interface Sketch extends Box {
  shapes: string;
  /** handles place where lines meet a body that is not a line part. */
  handles?: Handle[];
}

/** Port places a handle of a body on a line on one side of its drawing. */
export type Port = [key: string, side: location.Outer];

/** Layout is a sketch laid out in its box: the markup of its drawing, the width of the
 * drawing, and its handles. */
export interface Layout {
  svg: string;
  width: number;
  handles: schematic.symbol.Handle[];
}

const svgOf = (w: number, h: number, x: number, y: number, shapes: string): string =>
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${w} ${h}">` +
  `<g transform="translate(${x} ${y})">${shapes}</g></svg>`;

/** layout lays out a sketch that keeps one size in its own box, with a handle at each
 * point that the sketch places one. */
export const layout = ({ shapes, x0, x1, y0, y1, handles = [] }: Sketch): Layout => {
  const [w, h] = [n(x1 - x0), n(y1 - y0)];
  return {
    svg: svgOf(w, h, n(-x0), n(-y0), shapes),
    width: w,
    handles: handles.map(([key, side, [x, y]]) => ({
      key,
      position: { x: n(((x - x0) / w) * 1e6) / 1e6, y: n(((y - y0) / h) * 1e6) / 1e6 },
      orientation: side,
    })),
  };
};

/** POSITIONS place the handles of a body on a line, on the sides of its box. */
const POSITIONS: Record<location.Outer, { x: number; y: number }> = {
  left: { x: 0, y: 0.5 },
  right: { x: 1, y: 0.5 },
  top: { x: 0.5, y: 0 },
  bottom: { x: 0.5, y: 1 },
};

/**
 * layoutOnLine lays out a sketch of a body on a line in a box centered on the point
 * where its pipe meets it, margin past its farthest shape, so the pipe runs under the
 * body to its center. Its handles sit on the sides that ports name.
 */
export const layoutOnLine = (
  { shapes, x0, x1, y0, y1 }: Sketch,
  ports: readonly Port[],
  margin: number = 0,
): Layout => {
  const X = Math.max(-x0, x1) + margin;
  const Y = Math.max(-y0, y1) + margin;
  return {
    svg: svgOf(n(2 * X), n(2 * Y), n(X), n(Y), shapes),
    width: 2 * X,
    handles: ports.map(([key, side]) => ({
      key,
      position: POSITIONS[side],
      orientation: side,
    })),
  };
};

// A sketch is in pixels, so it undoes the scale that built-in drawings take.
const PIXELS = 1 / Primitive.BASE_SCALE;

/** BuiltinParams are the params of a built-in drawn from a sketch, past its markup and
 * its handles. */
export interface BuiltinParams extends Omit<
  Custom.BuiltinParams,
  "svg" | "handles" | "scale"
> {}

/** createBuiltin returns the spec of a built-in drawn from a sketch laid out in its
 * box, at one pixel to each unit of the sketch. */
export const createBuiltin = (
  { svg, handles }: Layout,
  params: BuiltinParams,
): schematic.symbol.Spec =>
  Custom.createBuiltin({ svg, handles, scale: PIXELS, ...params });
