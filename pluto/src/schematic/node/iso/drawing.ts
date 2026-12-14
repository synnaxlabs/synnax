// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";

/** GROUND is the color of the canvas, which the shapes of an ISO drawing fill with. */
const GROUND = "var(--pluto-gray-l0)";
/** LIQUID is the gray that fills a vessel up to its level. */
const LIQUID = "var(--pluto-gray-l4)";
const BODY = "pluto-iso__body";
const LEVEL = "pluto-iso__level";
const SOLID = "pluto--solid";
const DETAIL = "pluto--detail";
const ACTIVE = "active";
const VALUE = "value";

/**
 * GRAY fills the body of an ISO symbol while it is active. A built-in shows white as
 * the theme's brightest ink, and at 55% that ink reads as a mid gray on the ground of
 * either theme.
 */
const GRAY: schematic.symbol.Paint = {
  type: "color",
  value: { type: "fixed", value: color.construct("#ffffff8c") },
};

const NODE: schematic.symbol.Paint = { type: "node" };

const BODY_PART: schematic.symbol.Part = {
  key: "body",
  name: "Body",
  selectors: [`.${BODY}`],
};

const SOLID_PART: schematic.symbol.Part = {
  key: "solid",
  name: "Solid",
  selectors: [`.${SOLID}`],
};

const DETAIL_PART: schematic.symbol.Part = {
  key: "detail",
  name: "Detail",
  selectors: [`.${DETAIL}`],
};

const SOLID_LOOK: schematic.symbol.Look = { key: "solid", part: "solid", fill: NODE };

const SHAPE = /<(path|rect|circle|ellipse|polygon|polyline)\b([^>]*?)\s*(\/?)>/g;

// closed returns whether a shape bounds an area: a polyline never does, and a path
// does only when each of its subpaths ends in a close.
const closed = (tag: string, attrs: string): boolean => {
  if (tag === "polyline") return false;
  if (tag !== "path") return true;
  const subpaths = (/\sd="([^"]*)"/.exec(attrs)?.[1] ?? "")
    .split(/(?=[Mm])/)
    .map((sub) => sub.trim())
    .filter((sub) => sub !== "");
  return subpaths.length > 0 && subpaths.every((sub) => /[Zz]$/.test(sub));
};

/**
 * restyle returns one of Pluto's drawings in the look of the ISO set. Each closed
 * shape that sets no fill of its own, and is not a detail line, fills with the ground
 * and joins the body, which fills gray while the symbol is active. Solid shapes keep
 * the symbol's color, and lines and open strokes keep their stroke.
 */
const restyle = (svg: string): string =>
  svg.replace(SHAPE, (shape: string, tag: string, attrs: string, end: string) => {
    if (/\sfill=/.test(attrs) || attrs.includes(DETAIL) || !closed(tag, attrs))
      return shape;
    const classed = /\sclass="/.test(attrs)
      ? attrs.replace(/\sclass="/, ` class="${BODY} `)
      : `${attrs} class="${BODY}"`;
    return `<${tag}${classed} fill="${GROUND}"${end === "/" ? " /" : ""}>`;
  });

/** @returns a look that fills part gray while the active state is value. */
export const createFill = (
  value: number,
  part: string = BODY_PART.key,
): schematic.symbol.Look => ({
  key: part,
  part,
  when: { type: "equals", state: ACTIVE, values: [value] },
  fill: GRAY,
});

export interface CreateParams extends Pick<
  Custom.BuiltinParams,
  "svg" | "handles" | "family" | "scale" | "interactions"
> {
  /** parts are the parts that fills paint, beside the body. */
  parts?: schematic.symbol.Part[];
  /**
   * fills are the looks that show the state of a symbol with a family. They default to
   * a fill of the body while active.
   */
  fills?: schematic.symbol.Look[];
}

/**
 * @returns the spec of an ISO symbol: Pluto's own drawing in the symbol's color, filled
 * with the ground. A symbol with a family takes its states, commands, and click, and
 * shows its state with a gray fill in place of the colors of its entries. Its detail
 * lines are a part that a copy of it can paint.
 */
export const create = ({
  svg,
  family,
  parts = [],
  fills,
  ...rest
}: CreateParams): schematic.symbol.Spec => {
  const markup = restyle(svg);
  const solid = markup.includes(SOLID);
  const shows = family != null;
  return Custom.createBuiltin({
    ...rest,
    svg: markup,
    family,
    parts: [
      ...(shows ? [BODY_PART] : []),
      ...(solid ? [SOLID_PART] : []),
      ...(markup.includes(DETAIL) ? [DETAIL_PART] : []),
      ...parts,
    ],
    looks: [
      Custom.NODE_STROKE_LOOK,
      ...(solid ? [SOLID_LOOK] : []),
      ...(shows ? (fills ?? [createFill(1)]) : []),
    ],
  });
};

/** MARGIN is how far the outline of a vessel sits inside its box, so its wall shows
 * whole. */
const MARGIN = 2;
/**
 * SURFACE is how far above the gray of a vessel's liquid its surface line reaches: 1.5
 * px at the size of built-in drawings, which show at BASE_SCALE of their units.
 */
const SURFACE = 1.5 / Primitive.BASE_SCALE;

const n = (v: number): number => Math.round(v * 1000) / 1000;

/** Vessel is the outline of an ISO vessel, in the units of built-in drawings. */
export interface Vessel {
  width: number;
  height: number;
  /**
   * rx and ry are the radii of the corners: the domes at the ends of a cylinder, or
   * the round corners of a tank.
   */
  rx: number;
  ry: number;
}

// outline returns the path of the vessel's wall, MARGIN in from the top left.
const outline = ({ width: w, height: h, rx, ry }: Vessel): string => {
  const [x0, y0, x1, y1] = [MARGIN, MARGIN, MARGIN + w, MARGIN + h];
  const arc = (x: number, y: number): string =>
    `A${n(rx)} ${n(ry)} 0 0 1 ${n(x)} ${n(y)}`;
  return (
    `M${n(x0 + rx)} ${y0}H${n(x1 - rx)}${arc(x1, y0 + ry)}V${n(y1 - ry)}` +
    `${arc(x1 - rx, y1)}H${n(x0 + rx)}${arc(x0, y1 - ry)}V${n(y0 + ry)}` +
    `${arc(x0 + rx, y0)}Z`
  );
};

// wall returns the y of the wall at x on the top edge, from the top of the box.
const wall = ({ width: w, rx, ry }: Vessel, x: number): number => {
  const off = Math.max(0, Math.abs(x - w / 2) - (w / 2 - rx));
  return n(MARGIN + ry * (1 - Math.sqrt(1 - (off / rx) ** 2)));
};

/**
 * vesselHandles returns the eight points of a tank that places no nozzles, keyed as a
 * tank keys them: the middle of each side, and a quarter of the width in from each end
 * of the top and the bottom.
 */
const vesselHandles = (v: Vessel): schematic.symbol.Handle[] => {
  const [bw, bh] = [v.width + 2 * MARGIN, v.height + 2 * MARGIN];
  const point = (
    key: string,
    x: number,
    y: number,
    orientation: schematic.symbol.Handle["orientation"],
  ): schematic.symbol.Handle => ({
    key,
    position: { x: n((MARGIN + x) / bw), y: n(y / bh) },
    orientation,
  });
  const top = (x: number): number => wall(v, x);
  const bottom = (x: number): number => bh - wall(v, x);
  const [q1, mid, q3] = [v.width / 4, v.width / 2, (3 * v.width) / 4];
  return [
    point("1", mid, top(mid), "top"),
    point("2", q1, top(q1), "top"),
    point("3", q3, top(q3), "top"),
    point("4", mid, bottom(mid), "bottom"),
    point("5", q1, bottom(q1), "bottom"),
    point("6", q3, bottom(q3), "bottom"),
    { key: "7", position: { x: n(MARGIN / bw), y: 0.5 }, orientation: "left" },
    { key: "8", position: { x: n(1 - MARGIN / bw), y: 0.5 }, orientation: "right" },
  ];
};

const LEVEL_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

/**
 * @returns the spec of an ISO vessel. Its number state holds its level, and its liquid
 * fills gray up to it from the bottom, under an ink line at the surface. The line is a
 * copy of the liquid a little higher, in the symbol's color, so it ends at the wall.
 */
export const createVessel = (v: Vessel): schematic.symbol.Spec => {
  const d = outline(v);
  const [bw, bh] = [v.width + 2 * MARGIN, v.height + 2 * MARGIN];
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n(bw)} ${n(bh)}">` +
    `<path d="${d}" fill="${GROUND}" stroke="none" />` +
    `<path class="${LEVEL} ${SOLID}" d="${d}" ` +
    `transform="translate(0 -${n(SURFACE)})" fill="var(--pluto-symbol-display)" ` +
    `stroke="none" />` +
    `<path class="${LEVEL}" d="${d}" fill="${LIQUID}" stroke="none" />` +
    `<path d="${d}" />` +
    `</svg>`;
  return Custom.createBuiltin({
    svg,
    handles: vesselHandles(v),
    parts: [SOLID_PART, { key: "level", name: "Level", selectors: [`.${LEVEL}`] }],
    states: LEVEL_STATES,
    looks: [
      Custom.NODE_STROKE_LOOK,
      SOLID_LOOK,
      {
        key: "level",
        part: "level",
        motion: { type: "level", state: VALUE, side: "bottom" },
      },
    ],
  });
};
