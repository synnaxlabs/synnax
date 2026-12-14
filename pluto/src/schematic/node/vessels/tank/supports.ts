// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { dimensions, location, xy } from "@synnaxlabs/x";

import { type Corners, depth } from "@/schematic/node/vessels/tank/wall";

/** FLOOR is how far below a vessel's box its legs or its skirt stand, in pixels. */
const FLOOR = 18;
/** SADDLE_FLOOR is how far below a vessel's box its saddles stand, in pixels. */
const SADDLE_FLOOR = 16;
/** WIRE is the width of a line with no tube, in pixels. */
const WIRE = 2;
/** FAR reaches past any support, so a cut from a nozzle crosses all of them. */
const FAR = 1e5;

/** OFFERED holds the supports that a vessel of each shape stands or hangs on. */
const OFFERED: Record<schematic.VesselShape, schematic.VesselSupports[]> = {
  vertical: ["legs", "skirt", "lugs"],
  horizontal: ["saddles"],
  sphere: ["legs", "skirt"],
};

/** offered returns the supports that a vessel of the given shape stands or hangs on. */
export const offered = (
  shape: schematic.VesselShape = "vertical",
): schematic.VesselSupports[] => OFFERED[shape];

/**
 * fit returns the supports that a vessel of the given shape draws for the stored ones:
 * the stored ones where the shape takes them, else saddles on a horizontal vessel and
 * legs on any other.
 */
export const fit = (
  shape: schematic.VesselShape = "vertical",
  supports?: schematic.VesselSupports,
): schematic.VesselSupports | undefined => {
  if (supports == null || OFFERED[shape].includes(supports)) return supports;
  return shape === "horizontal" ? "saddles" : "legs";
};

/** floor returns how far below its box a vessel's supports reach, in pixels. */
export const floor = (
  shape?: schematic.VesselShape,
  supports?: schematic.VesselSupports,
): number => {
  const fitted = fit(shape, supports);
  if (fitted === "legs" || fitted === "skirt") return FLOOR;
  if (fitted === "saddles") return SADDLE_FLOOR;
  return 0;
};

/** Look is how a member of a support paints: in front of the vessel, behind it, or as
 * the opening of a door. */
export type Look = "front" | "back" | "door";

/** Steel is one member of a support, as SVG path data. */
export interface Steel {
  look: Look;
  d: string;
  /** lit is the edge of the member that catches the light. */
  lit?: string;
}

/** Support is one piece of what a vessel stands or hangs on, such as a leg with its
 * bracing, a lug, a saddle, or a skirt. Its members are in paint order. */
export type Support = Steel[];

/** Pipe is a line that leaves a vessel through its wall. */
export interface Pipe {
  side: location.Outer;
  /** at is where the line meets the wall, in pixels from the vessel's top left. */
  at: xy.XY;
  /** width is the line's full width, in pixels, absent for a line with no tube. */
  width?: number;
  /** length is how far the line runs out of the wall, in pixels, absent for a line
   * that runs on, such as a pipe. A blind nozzle's stub ends. */
  length?: number;
}

const n = (v: number): number => Math.round(v * 100) / 100;

/** rounded returns a rectangle centered on cx, cy with corners of radius r. */
const rounded = (cx: number, cy: number, w: number, h: number, r: number): string => {
  const [x0, x1, y0, y1] = [cx - w / 2, cx + w / 2, cy - h / 2, cy + h / 2];
  const a = (x: number, y: number): string => `A${n(r)},${n(r)} 0 0 1 ${n(x)},${n(y)}`;
  return (
    `M${n(x0 + r)},${n(y0)}H${n(x1 - r)}${a(x1, y0 + r)}V${n(y1 - r)}` +
    `${a(x1 - r, y1)}H${n(x0 + r)}${a(x0, y1 - r)}V${n(y0 + r)}${a(x0 + r, y0)}Z`
  );
};

/** plate returns a plate with its top left at x, y. Its top edge catches the light. */
const plate = (
  x: number,
  y: number,
  w: number,
  h: number,
  look: Look = "front",
): Steel => ({
  look,
  d: rounded(x + w / 2, y + h / 2, w, h, Math.min(1, h / 2, w / 2)),
  lit: `M${n(x + 1.2)},${n(y + 0.6)}H${n(x + w - 1.2)}`,
});

/** member returns a straight bar of width w from a to b. Its upper left edge catches
 * the light. */
const member = (a: xy.XY, b: xy.XY, w: number, look: Look = "front"): Steel => {
  const len = Math.hypot(b.x - a.x, b.y - a.y);
  let [nx, ny] = [-(b.y - a.y) / len, (b.x - a.x) / len];
  if (nx > 0 || (nx === 0 && ny > 0)) [nx, ny] = [-nx, -ny];
  const [ox, oy] = [(nx * w) / 2, (ny * w) / 2];
  const [tx, ty] = [(b.x - a.x) / len, (b.y - a.y) / len];
  const k = w / 2 - 0.6;
  return {
    look,
    d:
      `M${n(a.x + ox)},${n(a.y + oy)}L${n(b.x + ox)},${n(b.y + oy)}` +
      `L${n(b.x - ox)},${n(b.y - oy)}L${n(a.x - ox)},${n(a.y - oy)}Z`,
    lit:
      `M${n(a.x + nx * k + tx * 0.6)},${n(a.y + ny * k + ty * 0.6)}` +
      `L${n(b.x + nx * k - tx * 0.6)},${n(b.y + ny * k - ty * 0.6)}`,
  };
};

/** Body is what a support needs to know of the vessel it holds up. */
interface Body {
  width: number;
  height: number;
  /** knee is where the bottom head meets the shell, from the top of the box. */
  knee: number;
  /** shoulder is where the top head meets the shell, from the top of the box. */
  shoulder: number;
  /** bottom returns the bottom of the outline at x. */
  bottom: (x: number) => number;
  /** ends is how far each end's head runs along the bottom of a vessel that lies
   * down. */
  ends: number;
}

const bodyOf = (dims: dimensions.Dimensions, c: Corners): Body => {
  const { width, height } = dims;
  return {
    width,
    height,
    knee: height - Math.max(c.bottomLeft.y, c.bottomRight.y),
    shoulder: Math.max(c.topLeft.y, c.topRight.y),
    bottom: (x) =>
      height - Math.max(depth(c.bottomLeft, x), depth(c.bottomRight, width - x)),
    ends: Math.max(c.bottomLeft.x, c.bottomRight.x),
  };
};

/** SIDES holds the x of each side of a vessel as a share of its width, and the way out
 * of the vessel there. */
const SIDES: Array<[number, number]> = [
  [0, -1],
  [1, 1],
];

/**
 * legs stand a vessel on a leg at each side, from a pad on its shell to a base plate,
 * braced to a rear leg under its bottom head. A sphere's legs meet it at its middle.
 */
const legs = (b: Body, sphere: boolean): Support[] => {
  const { width, knee, shoulder, bottom } = b;
  const low = b.height + FLOOR;
  const top = sphere ? knee - 4 : Math.max(knee - 26, shoulder + 3);
  return SIDES.map(([share, s]) => {
    const xo = share * width;
    const xc = xo + s;
    const xb = width / 2 + s * width * 0.24;
    const y0 = Math.max(knee + 6, bottom(xb) + 2);
    const braces =
      y0 < low - 6
        ? [
            member({ x: xc, y: y0 }, { x: xb, y: low - 6 }, 1.8, "back"),
            member({ x: xc, y: low - 6 }, { x: xb, y: y0 }, 1.8, "back"),
          ]
        : [];
    return [
      member({ x: xb, y: bottom(xb) - 4 }, { x: xb, y: low - 3 }, 4, "back"),
      plate(xb - 5, low - 3, 10, 3, "back"),
      ...braces,
      plate(xo - (s < 0 ? 5 : -0.5), top - 3, 5.5, 16),
      member({ x: xc, y: top }, { x: xc, y: low - 3 }, 5),
      plate(xc - 7, low - 3, 14, 3),
    ];
  });
};

/** DOOR is the width and height of a skirt's access door, in pixels. */
const DOOR = { width: 14, height: 18 };

/**
 * skirt stands a vessel on a shell under its bottom head, with a ring at its base and
 * an access door clear of the pipes that leave the bottom. A sphere's skirt is
 * narrower than the sphere, and meets it below its middle.
 */
const skirt = (b: Body, sphere: boolean, pipes: Pipe[]): Support => {
  const { width, knee, bottom } = b;
  const low = b.height + FLOOR;
  const cx = width / 2;
  const half = sphere ? 0.35 * width : cx;
  const [xl, xr] = [cx - half, cx + half];
  const top = sphere ? bottom(xl) - 2 : knee - 2;
  const span = xr - xl;
  const below = pipes.filter((p) => p.side === "bottom");
  const door = [0.25, -0.25, 0]
    .map((k) => cx + k * span)
    .find(
      (x) =>
        below.every(
          (p) => Math.abs(p.at.x - x) > DOOR.width / 2 + (p.width ?? WIRE) / 2 + 1,
        ) &&
        x - DOOR.width / 2 > xl + 3 &&
        x + DOOR.width / 2 < xr - 3,
    );
  const shell: Steel = {
    look: "front",
    d: rounded(cx, (top + low - 3) / 2, span, low - 3 - top, 0.5),
    lit: `M${n(xl + 0.6)},${n(top + 1)}V${n(low - 4)}`,
  };
  const opening: Steel[] =
    door == null
      ? []
      : [{ look: "door", d: rounded(door, low - 17, DOOR.width, DOOR.height, 3) }];
  return [shell, ...opening, plate(xl - 4, low - 3, span + 8, 3)];
};

/** LUG_CLEAR is how far above the middle of a vessel its lugs sit at the least, so a
 * pipe from a side nozzle passes under them. */
const LUG_CLEAR = 24;

/**
 * lugs hang a vessel from a lug on each side, a gusseted plate that rests on a beam,
 * above its middle and below its top head.
 */
const lugs = (b: Body): Support[] => {
  const { width, height, shoulder } = b;
  const cy = height / 2;
  const yb = Math.max(shoulder + 15, Math.min(cy - 0.12 * height, cy - LUG_CLEAR));
  return SIDES.map(([share, s]) => {
    const xo = share * width;
    const xc = xo + 8 * s;
    return [
      {
        look: "front",
        d: `M${n(xo)},${n(yb - 15)}L${n(xo + 11 * s)},${n(yb)}L${n(xo)},${n(yb)}Z`,
      },
      plate(Math.min(xo, xo + 14 * s), yb, 14, 2.5),
      plate(xc - 6, yb + 2.5, 12, 2),
      member({ x: xc, y: yb + 4.5 }, { x: xc, y: yb + 10 }, 2),
      plate(xc - 6, yb + 10, 12, 2),
    ];
  });
};

/**
 * saddles rest a vessel that lies down on two saddles, each a plate under its shell, a
 * web with a rib, and a base plate. Each sits on the shell, clear of the heads.
 */
const saddles = (b: Body): Support[] => {
  const { width, height, ends } = b;
  const cx = width / 2;
  const low = height + SADDLE_FLOOR;
  const offset = Math.max(Math.min(0.28 * width, cx - ends - 14), 15);
  return [cx - offset, cx + offset].map((xs) => [
    plate(xs - 14, height - 1, 28, 3.5),
    {
      look: "front",
      d:
        `M${n(xs - 10)},${n(height + 2.5)}L${n(xs - 13)},${n(low - 3)}` +
        `H${n(xs + 13)}L${n(xs + 10)},${n(height + 2.5)}Z`,
      lit: `M${n(xs)},${n(height + 3.5)}V${n(low - 4)}`,
    },
    plate(xs - 16, low - 3, 32, 3),
  ]);
};

export interface StandParams {
  dimensions: dimensions.Dimensions;
  /** corners are the corners of the vessel's outer edge. */
  corners: Corners;
  shape?: schematic.VesselShape;
  supports?: schematic.VesselSupports;
  /** pipes are the lines that leave the vessel, which a skirt's door keeps clear of. */
  pipes: Pipe[];
}

/**
 * stand returns what a vessel stands or hangs on, in pixels from the top left of its
 * box, for the supports that its shape takes (see fit). Supports draw behind the
 * vessel, and reach below its box by at most its floor.
 */
export const stand = ({
  dimensions: dims,
  corners: c,
  shape,
  supports,
  pipes,
}: StandParams): Support[] => {
  const body = bodyOf(dims, c);
  const sphere = shape === "sphere";
  switch (fit(shape, supports)) {
    case "legs":
      return legs(body, sphere);
    case "skirt":
      return [skirt(body, sphere, pipes)];
    case "lugs":
      return lugs(body);
    case "saddles":
      return saddles(body);
    default:
      return [];
  }
};

/**
 * cuts returns the bands where pipes leave the vessel, as SVG path data: each runs out
 * of the wall from where its pipe meets it, as wide as the pipe, to the pipe's end or
 * on, with half a pixel to spare. A support gives way in them, so each pipe and each
 * blind stub passes in front of what the vessel stands on.
 */
export const cuts = (pipes: Pipe[]): string =>
  pipes
    .map(({ side, at, width = WIRE, length = FAR }) => {
      const half = width / 2 + 0.5;
      const reach = length + 0.5;
      const [x0, x1, y0, y1] = {
        top: [at.x - half, at.x + half, at.y - reach, at.y],
        bottom: [at.x - half, at.x + half, at.y, at.y + reach],
        left: [at.x - reach, at.x, at.y - half, at.y + half],
        right: [at.x, at.x + reach, at.y - half, at.y + half],
      }[side];
      return `M${n(x0)},${n(y0)}H${n(x1)}V${n(y1)}H${n(x0)}Z`;
    })
    .join("");
