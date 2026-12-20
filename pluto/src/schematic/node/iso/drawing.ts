// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";

/** LIQUID is the gray that fills a vessel up to its level. */
const LIQUID = "var(--pluto-gray-l4)";
const BODY = "pluto-iso__body";
const LEVEL = "pluto-iso__level";
const DETAIL = "pluto--detail";
const ACTIVE = "active";
const VALUE = "value";

/** ON is how strong the body of an active symbol fills: as an open valve does. */
const ON = 0.4;

const BODY_PART: schematic.symbol.Part = {
  key: "body",
  name: "Body",
  selectors: [`.${BODY}`],
};

const SOLID_PART: schematic.symbol.Part = {
  key: "solid",
  name: "Solid",
  selectors: [`.${Custom.SOLID}`],
};

const DETAIL_PART: schematic.symbol.Part = {
  key: "detail",
  name: "Detail",
  selectors: [`.${DETAIL}`],
};

const SOLID_LOOK: schematic.symbol.Look = {
  key: "solid",
  part: "solid",
  fill: Custom.NODE,
};

const SHAPE = /<(path|rect|circle|ellipse|polygon|polyline)\b([^>]*?)\s*(\/?)>/g;

/** ARGS is how many numbers each path command takes per step. */
const ARGS: Record<string, number> = {
  M: 2,
  L: 2,
  T: 2,
  H: 1,
  V: 1,
  C: 6,
  S: 4,
  Q: 4,
  A: 7,
};

const NUMBER = /-?(?:\d+\.?\d*|\.\d+)(?:e[-+]?\d+)?/gi;

// encloses returns whether a subpath of path data bounds an area: it ends in a close,
// or it comes back to where it starts.
const encloses = (sub: string): boolean => {
  if (/[Zz]$/.test(sub)) return true;
  let [x, y, sx, sy] = [0, 0, 0, 0];
  for (const [, command, args] of sub.matchAll(/([A-Za-z])([^A-Za-z]*)/g)) {
    const name = command.toUpperCase();
    const step = ARGS[name];
    if (step == null) return false;
    const relative = command !== name;
    const v = (args.match(NUMBER) ?? []).map(Number);
    for (let i = 0; i + step <= v.length; i += step) {
      const [ox, oy] = relative ? [x, y] : [0, 0];
      if (name === "H") x = ox + v[i];
      else if (name === "V") y = oy + v[i];
      else [x, y] = [ox + v[i + step - 2], oy + v[i + step - 1]];
      if (name === "M" && i === 0) [sx, sy] = [x, y];
    }
  }
  return Math.hypot(x - sx, y - sy) < 0.05;
};

// fill puts a shape in the body, filled with the ground, keeping its classes. The body
// of a symbol that shows its state is empty until a look tints it, over a copy of the
// shape that holds the ground.
const fill = (tag: string, attrs: string, end: string, shows: boolean): string => {
  const classed = /\sclass="/.test(attrs)
    ? attrs.replace(/\sclass="/, ` class="${BODY} `)
    : `${attrs} class="${BODY}"`;
  const close = end === "/" ? " /" : "";
  if (!shows) return `<${tag}${classed} fill="${Sketch.GROUND}"${close}>`;
  const ground = attrs.replace(/\sclass="[^"]*"/, "");
  return (
    `<${tag}${ground} fill="${Sketch.GROUND}" stroke="none" />` +
    `<${tag}${classed} fill="none" fill-opacity="${ON}"${close}>`
  );
};

/**
 * restyle returns one of Pluto's drawings in the look of the ISO set. Each part of a
 * shape that bounds an area, sets no fill of its own, and is not a detail line fills
 * with the ground and joins the body, which fills while the symbol is active. A path
 * splits into the subpaths that bound an area and the strokes that do not, so a casing
 * fills and the lines on it stay lines. Solid shapes keep the symbol's color.
 */
const restyle = (svg: string, shows: boolean): string =>
  svg.replace(SHAPE, (shape: string, tag: string, attrs: string, end: string) => {
    if (/\sfill=/.test(attrs) || attrs.includes(DETAIL) || tag === "polyline")
      return shape;
    if (tag !== "path") return fill(tag, attrs, end, shows);
    const subpaths = (/\sd="([^"]*)"/.exec(attrs)?.[1] ?? "")
      .split(/(?=[Mm])/)
      .map((sub) => sub.trim())
      .filter((sub) => sub !== "");
    const area = subpaths.filter(encloses);
    const strokes = subpaths.filter((sub) => !encloses(sub));
    if (area.length === 0) return shape;
    const withD = (d: string[]): string =>
      attrs.replace(/\sd="[^"]*"/, ` d="${d.join("")}"`);
    if (strokes.length === 0 || end !== "/") return fill(tag, attrs, end, shows);
    return `${fill(tag, withD(area), end, shows)}<${tag}${withD(strokes)} />`;
  });

/**
 * @returns the looks that fill part while active is value, in the symbol's color. A
 * symbol with no color fills in the theme's ink, as its strokes draw.
 */
export const createFills = (
  value: number,
  part: string = BODY_PART.key,
): schematic.symbol.Look[] => {
  const when: schematic.symbol.Condition = {
    type: "equals",
    state: ACTIVE,
    values: [value],
  };
  // Node paint sets nothing on a symbol with no color, so the ink under it shows.
  return [
    { key: `${part}_ink`, part, when, fill: { type: "theme", role: "key" } },
    { key: part, part, when, fill: Custom.NODE },
  ];
};

export interface CreateParams extends Pick<
  Custom.BuiltinParams,
  "svg" | "handles" | "family" | "scale" | "interactions" | "padding"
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
 * shows its state with a fill in that color in place of the colors of its entries, so
 * its drawing needs a shape that bounds an area. Its detail lines are a part that a
 * copy of it can paint.
 */
export const create = ({
  svg,
  family,
  parts = [],
  fills,
  ...rest
}: CreateParams): schematic.symbol.Spec => {
  const shows = family != null;
  const markup = restyle(svg, shows);
  const solid = markup.includes(Custom.SOLID);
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
      ...(shows ? (fills ?? createFills(1)) : []),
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
    `<path d="${d}" fill="${Sketch.GROUND}" stroke="none" />` +
    `<path class="${LEVEL} ${Custom.SOLID}" d="${d}" ` +
    `transform="translate(0 -${n(SURFACE)})" fill="${Sketch.COLOR}" ` +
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
