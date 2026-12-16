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
import { Part } from "@/schematic/node/common/part";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = [x: number, y: number];

/** TAP is how far an instrument tap stands out of its pipe's wall. */
const TAP = 9.5;
const FLANGE = 3;
export const MOUNT = { pressure: TAP, process: TAP, level: FLANGE };
/** WELL is how far a thermowell stands out of its pipe's wall. */
const WELL = 7.5;
export const PROBE_TIP = { temperature: Part.WELL_TIP, humidity: 1.7 };
const MARGIN = 1;
/** WIRE is the width of a line with no tube, which a current sensor's wire draws at. */
const WIRE = 2;
/** TRAVEL is how far a displacement sensor's core moves each way from its middle. */
const TRAVEL = 4;

/** GRILLE is the color of a sintered filter or a sensing face. */
const GRILLE = "var(--pluto-gray-l8)";

/** BODY paints the beam, shaft, or wall that a sensor sits on. It is darker than the
 * sensor's steel, so the sensor stands in front of it. */
const BODY: Sketch.Steel = {
  fill: "var(--pluto-gray-l2)",
  edge: "var(--pluto-gray-l5)",
  lit: "var(--pluto-gray-l7)",
};

/** READING marks the bar of a display, which fills with the value a sensor reads. */
const READING = "pluto-sensor__reading";
/** TUBE_CLASS marks the walls of an impulse tube, which take the color of the node. */
const TUBE_CLASS = "pluto-sensor__tube";
/** WIRE_CLASS marks the wire that a current sensor rings. */
const WIRE_CLASS = "pluto-sensor__wire";
/** CORE marks the part of a displacement sensor that moves with its value. */
const CORE = "pluto-sensor__core";
/** CONTACT marks the contact of a switch, which takes the color of its state. */
const CONTACT = "pluto-sensor__contact";
/** OPEN marks the blade of a switch's contact while the contact is open. */
const OPEN = "pluto-sensor__open";
/** CLOSED marks the blade of a switch's contact while the contact is closed. */
const CLOSED = "pluto-sensor__closed";
/** LIGHT marks the light of a position switch, which is lit while the switch is
 * made. */
const LIGHT = "pluto-sensor__light";

const n = (v: number): number => Math.round(v * 100) / 100;
const rad = (deg: number): number => (deg * Math.PI) / 180;

const ring = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** path draws d with attrs, each of which has a leading space. */
const path = (d: string, attrs: string): string => `<path d="${d}"${attrs} />`;

const circle = (x: number, y: number, r: number, attrs: string): string =>
  `<circle cx="${n(x)}" cy="${n(y)}" r="${n(r)}"${attrs} />`;

/** solid is the fill and edge of a part painted in look. */
const solid = (look: Sketch.Steel): string =>
  ` fill="${look.fill}" stroke="${look.edge}" stroke-width="1" stroke-linejoin="round"`;

/** F paints shapes in the sensor's steel. */
const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/**
 * stub is a short piece of the body a sensor sits on, from (x0, y0) to (x1, y1). cut
 * names the sides where the piece is broken off; they end in a wave.
 */
const stub = (
  x0: number,
  y0: number,
  x1: number,
  y1: number,
  cut: location.Outer[] = [],
): Sketch.Shape => {
  const wave = ([ax, ay]: Point, [bx, by]: Point): string => {
    const [dx, dy] = [bx - ax, by - ay];
    const len = Math.hypot(dx, dy);
    const [nx, ny] = [(-dy / len) * 2.2, (dx / len) * 2.2];
    return (
      `C${n(ax + dx / 3 + nx)} ${n(ay + dy / 3 + ny)} ` +
      `${n(ax + (2 * dx) / 3 - nx)} ${n(ay + (2 * dy) / 3 - ny)} ${n(bx)} ${n(by)}`
    );
  };
  const side = (name: location.Outer, a: Point, b: Point): string =>
    cut.includes(name) ? wave(a, b) : `L${n(b[0])} ${n(b[1])}`;
  const d =
    `M${n(x0)} ${n(y0)}${side("top", [x0, y0], [x1, y0])}` +
    `${side("right", [x1, y0], [x1, y1])}${side("bottom", [x1, y1], [x0, y1])}` +
    `${side("left", [x0, y1], [x0, y0])}Z`;
  const lit = cut.includes("top")
    ? `M${n(x0 + 0.6)} ${n(y0 + 3)}V${n(y1 - 3)}`
    : `M${n(x0 + (cut.includes("left") ? 3 : 1.2))} ${n(y0 + 0.6)}` +
      `H${n(x1 - (cut.includes("right") ? 3 : 1.2))}`;
  return { d, lit };
};

/** B paints pieces of the bodies that sensors sit on. */
const B = (...shapes: Sketch.Shape[]): string => Sketch.paint(BODY, ...shapes);

/**
 * square draws a switch's head on a neck from y up: a square housing whose window
 * shows the contact, open while the switch is normal and closed when it trips.
 */
const square = (y: number): string => {
  const cy = y - 11.5;
  const [x0, x1, yc] = [-2.6, 2.6, cy + 1.6];
  const L = x1 - x0 + 0.3;
  const blade = (deg: number, className: string): string =>
    Sketch.stroke(
      `M${n(x0)} ${n(yc)}L${n(x0 + L * Math.cos(rad(deg)))} ` +
        `${n(yc + L * Math.sin(rad(deg)))}`,
      Sketch.COLOR,
      1.2,
      { className: `${CONTACT} ${className}` },
    );
  return (
    F(Sketch.plate(-2.5, y - 4.6, 5, 5, 0.5)) +
    F({ d: Sketch.rounded(0, cy, 15, 15, 3.5), lit: `M-4 ${n(cy - 6.9)}H4` }) +
    Sketch.fill(Sketch.rounded(0, cy, 10, 10, 2), Sketch.GROUND) +
    Sketch.stroke(
      `M-4 ${n(yc)}H${n(x0)}M${n(x1)} ${n(yc)}H4M${n(x1)} ${n(yc)}V${n(yc - 2)}`,
      Sketch.COLOR,
      1,
      { className: CONTACT },
    ) +
    blade(-32, OPEN) +
    blade(0, CLOSED)
  );
};

/** LineKind draws a sensor that stands on a pipe of half width a, along x, with the
 * pipe meeting it at the origin. */
type LineKind = (a: number, px: number, length?: number) => Sketch.Sketch;

const extension = (y: number, mount: number): string =>
  y < mount ? F({ d: Sketch.plate(-1.6, y, 3.2, mount - y, 0.4).d }) : "";

const LINE = {
  /** pressure draws a transmitter on an instrument tap. */
  pressure: (a, px, height = TAP) => {
    const tap = Part.shapesOf("tap", a, px);
    const y = -a - height;
    return {
      shapes: tap.shapes + extension(y, tap.y0) + Sketch.head(0, y, READING),
      x0: -8,
      x1: 8,
      y0: y - Sketch.HEAD - 0.5,
      y1: a,
    };
  },
  /** temperature draws a transmitter on an extension neck and a union, on a
   * thermowell. */
  temperature: (a, _, depth) => {
    const well = Part.well(a, depth == null ? undefined : depth - a);
    const y0 = -a - WELL;
    const top = y0 - 10;
    return {
      shapes:
        well.shapes +
        F(Sketch.plate(-1.6, top, 3.2, y0 - top + 0.5, 0.4)) +
        F(Sketch.plate(-3, top + 3.5, 6, 2.6, 0.6)) +
        Sketch.head(0, top, READING),
      x0: -8,
      x1: 8,
      y0: top - Sketch.HEAD - 0.5,
      y1: depth == null ? a : Math.max(a, depth - a),
    };
  },
  /**
   * humidity draws a transmitter whose probe passes through a gland into the gas, with
   * a sintered filter at its tip.
   */
  humidity: (a, _, depth) => {
    const top = -a - 9;
    const tip = (depth == null ? PROBE_TIP.humidity : depth - a) - 0.2;
    const slots = [4.2, 2.6, 1].map((d) => `M-1.3 ${n(tip - d)}H1.3`).join("");
    return {
      shapes:
        F(Sketch.plate(-1.8, top, 3.6, tip - top - 2, 0.6)) +
        Sketch.fill(Sketch.rounded(0, tip - 2.6, 4.6, 5.6, 1.4), GRILLE) +
        Sketch.stroke(slots, Sketch.GROUND, 0.7, { cap: "butt" }) +
        F(Sketch.plate(-4.5, -a - 3.2, 9, 3.4, 0.8)) +
        Sketch.head(0, top, READING),
      x0: -8,
      x1: 8,
      y0: top - Sketch.HEAD - 0.5,
      y1: Math.max(a, tip + 0.2),
    };
  },
  /** process draws a switch on an instrument tap. */
  process: (a, px, height = TAP) => {
    const tap = Part.shapesOf("tap", a, px);
    const y = -a - height;
    return {
      shapes: tap.shapes + extension(y, tap.y0) + square(y),
      x0: -8,
      x1: 8,
      y0: y - Sketch.HEAD - 0.5,
      y1: a,
    };
  },
  /**
   * level draws a radar on the flange at the end of a pipe that rises from a vessel's
   * top nozzle, with the pipe meeting it at the center of the flange's seam. Its horn
   * hangs in the pipe.
   */
  level: (a, px, height = FLANGE) => {
    const flange = Part.shapesOf("flange", a);
    const mouth = 14;
    const bore = a - Tube.WALL / px;
    const neck = Math.min(1.8, bore);
    const lip = bore - 0.7 / px;
    const horn = `M${n(-neck)} 3L${n(neck)} 3L${n(lip)} ${mouth}H${n(-lip)}Z`;
    return {
      shapes:
        Sketch.group(' transform="rotate(90)"', flange.shapes) +
        F({ d: horn }) +
        extension(-height, -FLANGE) +
        Sketch.head(0, -height, READING),
      x0: -Math.max(8, flange.y1),
      x1: Math.max(8, flange.y1),
      y0: -height - Sketch.HEAD - 0.5,
      y1: mouth + 0.5,
    };
  },
} as const satisfies Record<string, LineKind>;

/** LineKindName names a kind of sensor that stands on a line. */
export type LineKindName = keyof typeof LINE;

/**
 * analyzer draws an analyzer cabinet fed by a sample tube from below and vented above.
 * Its display shows a bar for each component it reads.
 */
const analyzer = (): Sketch.Sketch => {
  const [w, h] = [48, 34];
  const bars = [22, 12, 17].map((l, i) => `M-14 ${n(-9 + 4.2 * i)}h${l}`).join("");
  return {
    shapes:
      F({
        d: Sketch.rounded(0, 0, w, h, 2.5),
        lit: `M${n(-w / 2 + 2)} ${n(-h / 2 + 0.6)}H${n(w / 2 - 2)}`,
      }) +
      Sketch.fill(Sketch.rounded(-1, -4.6, 34, 16, 2), Sketch.GROUND) +
      Sketch.display(bars, 1.6, READING),
    x0: -w / 2 - 0.5,
    x1: w / 2 + 0.5,
    y0: -h / 2 - 0.5,
    y1: h / 2 + 0.5,
    handles: [
      ["1", "bottom", [-12, h / 2]],
      ["2", "top", [12, -h / 2]],
    ],
  };
};

/**
 * proximity draws an inductive position switch whose sensing face is at 0, at the
 * target flag on a valve stem, with its barrel through a bracket held by two nuts.
 * Its light is lit while the switch is made.
 */
const proximity = (): Sketch.Sketch => {
  const h = 7;
  const threads = Array.from(
    { length: 13 },
    (_, k) => `M${5 + 2 * k} ${n(-h / 2 + 1)}V${n(h / 2 - 1)}`,
  ).join("");
  return {
    shapes:
      B(
        stub(-46, -18, -38, 18, ["top", "bottom"]),
        stub(-38, -7, -3, 7),
        stub(16, -14, 24, 14, ["top", "bottom"]),
      ) +
      F({ d: Sketch.rounded(16.4, 0, 28, h, 1.2), lit: `M4 ${n(-h / 2 + 0.6)}H29` }) +
      Sketch.stroke(threads, Sketch.STEEL.edge, 0.8, { cap: "butt" }) +
      Sketch.fill(Sketch.rounded(1.6, 0, 3.2, h - 1, 1), GRILLE) +
      F(Sketch.plate(13, -5.2, 3, 10.4, 0.6), Sketch.plate(24, -5.2, 3, 10.4, 0.6)) +
      Sketch.fill(Sketch.rounded(31.6, 0, 2.4, 5, 0.8), Sketch.QUIET, LIGHT),
    x0: -46.5,
    x1: 33,
    y0: -18.5,
    y1: 18.5,
    handles: [["1", "right", [32.8, 0]]],
  };
};

/** wall draws the stub of a wall that a detector stands off, from x -10 to 0. */
const wall = (): string => B(stub(-10, -16, 0, 24, ["top", "bottom"]));

/**
 * gas draws a gas detector that stands off a wall at 0 on an arm: a head with its
 * display, and the sensor below it, open to the air through a sintered filter.
 */
const gas = (): Sketch.Sketch => {
  const x = 22;
  const slots = [-2.4, 0, 2.4].map((d) => `M${n(x + d)} 14V16.6`).join("");
  return {
    shapes:
      wall() +
      F(Sketch.plate(0, -7, 3, 14, 0.6)) +
      F(
        Sketch.plate(2.5, -1.8, x - 8, 3.6, 0.5),
        Sketch.plate(x - 3.6, 4, 7.2, 10.4, 1),
      ) +
      Sketch.fill(Sketch.rounded(x, 15.4, 8.6, 3.8, 1.2), GRILLE) +
      Sketch.stroke(slots, Sketch.GROUND, 0.8, { cap: "butt" }) +
      Sketch.housing(x, 0, READING),
    x0: -10.5,
    x1: x + 8,
    y0: -16.5,
    y1: 24.5,
    handles: [["1", "left", [-10, 0]]],
  };
};

/** TILT is how far below level a flame detector looks, in degrees. */
const TILT = 28;

/**
 * flame draws a flame detector that stands off a wall at 0 on a swivel and looks down
 * at the area it guards. Its dashed cone is its field of view.
 */
const flame = (): Sketch.Sketch => {
  const eye = 21.4;
  const edge = (deg: number): string => {
    const [c, s] = [Math.cos(rad(deg)), Math.sin(rad(deg))];
    return `M${n(eye + 4 * c)} ${n(4 * s)}L${n(eye + 30 * c)} ${n(30 * s)}`;
  };
  // The cone's far end, turned down by the tilt, bounds the drawing.
  const far = (deg: number): Point => {
    const [x, y] = [eye + 30 * Math.cos(rad(deg)), 30 * Math.sin(rad(deg))];
    const [c, s] = [Math.cos(rad(TILT)), Math.sin(rad(TILT))];
    return [13 + x * c - y * s, x * s + y * c];
  };
  const [low, high] = [far(24), far(-24)];
  return {
    shapes:
      wall() +
      F(Sketch.plate(0, -8, 3, 16, 0.6)) +
      F(Sketch.plate(2.5, -2, 9, 4, 0.5)) +
      Sketch.group(
        ` transform="translate(13 0) rotate(${TILT})"`,
        Sketch.stroke(edge(-24) + edge(24), Sketch.REST, 0.8, {
          extra: ' stroke-dasharray="1.5 2.5" opacity="0.6"',
        }) +
          F(Sketch.plate(6.2, 8.6, 5.6, 3.2, 0.6)) +
          F({ d: Sketch.rounded(9.5, 0, 15, 18, 3), lit: "M4.5 -8.4H14.5" }) +
          F(Sketch.plate(16, -10.4, 3.4, 20.8, 1)) +
          Sketch.fill("M19.4 -5.6A2.4 5.6 0 0 1 19.4 5.6Z", GRILLE) +
          Sketch.stroke("M20.1 -3.4A1.6 4 0 0 1 20.9 -1", Sketch.KEY, 0.9),
      ) +
      circle(13, 0, 3.4, solid(Sketch.STEEL)) +
      circle(13, 0, 1.1, ` fill="${Sketch.STEEL.lit}" stroke="none"`),
    x0: -10.5,
    x1: n(Math.max(low[0], high[0]) + 0.5),
    y0: -16.5,
    y1: n(Math.max(24.5, low[1] + 0.5)),
    handles: [["1", "left", [-10, 0]]],
  };
};

/**
 * load draws an S-beam load cell in tension, hung 12 below one body and holding another
 * 12 under it. Its two slots, cut from opposite sides, make the S.
 */
const load = (): Sketch.Sketch => {
  const [w, h, r] = [24, 36, 12];
  const slot = (s: number): string =>
    Sketch.rounded(-s * 2.6, -s * 7, 20, 3, 1.5) + ring(s * 7.4, -s * 7, 2.3);
  return {
    shapes:
      B(
        stub(-26, -h / 2 - r - 14, 26, -h / 2 - r, ["left", "right"]),
        stub(-26, h / 2 + r, 26, h / 2 + r + 18, ["bottom"]),
      ) +
      F(
        Sketch.plate(-2, -h / 2 - r, 4, r + 1, 0.4),
        Sketch.plate(-2, h / 2 - 1, 4, r + 1, 0.4),
      ) +
      F(
        Sketch.plate(-4, -h / 2 - 4.8, 8, 3.4, 0.6),
        Sketch.plate(-4, h / 2 + 1.4, 8, 3.4, 0.6),
      ) +
      F(Sketch.plate(w / 2 - 0.5, -3, 4.6, 6, 0.8)) +
      F({
        d: Sketch.rounded(0, 0, w, h, 2),
        lit: `M${n(-w / 2 + 1.6)} ${n(-h / 2 + 0.6)}H${n(w / 2 - 1.6)}`,
      }) +
      Sketch.fill(slot(1) + slot(-1), Sketch.GROUND),
    x0: -26.5,
    x1: 26.5,
    y0: -h / 2 - r - 14.5,
    y1: h / 2 + r + 18.5,
    handles: [["1", "right", [w / 2 + 4.1, 0]]],
  };
};

/**
 * strain draws a foil strain gauge bonded on a beam, seen face on: its grid along x,
 * its two solder tabs, and the lead from its tabs to the edge of the beam.
 */
const strain = (): Sketch.Sketch => {
  const grid = "M9 -5H-10V-3H6V-1H-10V1H6V3H-10V5H9";
  const tabs =
    Sketch.rounded(10, -4.2, 3.2, 3.6, 0.6) + Sketch.rounded(10, 4.2, 3.2, 3.6, 0.6);
  return {
    shapes:
      B(stub(-24, -20, 24, 20, ["left", "right"])) +
      path(
        Sketch.rounded(0, 0, 28, 14, 1.5),
        ` fill="${Sketch.GROUND}" stroke="${BODY.lit}" stroke-width="0.8"`,
      ) +
      Sketch.stroke(grid, Sketch.KEY, 0.8) +
      Sketch.fill(tabs, Sketch.KEY) +
      Sketch.stroke("M11.6 0H24", Sketch.REST, 1, { cap: "butt" }),
    x0: -24.5,
    x1: 24.5,
    y0: -20.5,
    y1: 20.5,
    handles: [["1", "right", [24, 0]]],
  };
};

/**
 * accel draws an accelerometer studded to a surface at 0: a hex base, a body with its
 * axis arrow, and a connector on its side.
 */
const accel = (): Sketch.Sketch => ({
  shapes:
    B(stub(-20, 0, 20, 18, ["left", "right"])) +
    F(Sketch.plate(-7, -3, 14, 3.2, 0.5)) +
    Sketch.stroke("M-3.5 -2.6V-0.4M3.5 -2.6V-0.4", Sketch.STEEL.edge, 1, {
      cap: "butt",
    }) +
    F(Sketch.plate(5, -12.2, 4.6, 4.6, 0.8)) +
    F({ d: Sketch.rounded(0, -10, 11, 14, 2), lit: "M-3.6 -16.4H3.6" }) +
    Sketch.stroke("M0 -5.4V-13.4M-1.9 -11.4L0 -13.4L1.9 -11.4", Sketch.REST, 1),
  x0: -20.5,
  x1: 20.5,
  y0: -17.5,
  y1: 18.5,
  handles: [["1", "right", [9.6, -9.9]]],
});

/**
 * lvdt draws a displacement sensor along x from its clamp at 0: a body, and a core rod
 * that goes to a rod end on the part that moves. The rod, its end, and the part move
 * with the value the sensor reads.
 */
const lvdt = (): Sketch.Sketch => {
  const [L, r, gap] = [44, 4.5, 30];
  const end = L + gap;
  const core =
    F(Sketch.plate(L - 6, -1.1, gap + 6, 2.2, 0.6)) +
    path(
      ring(end, 0, 3.4) + ring(end, 0, 1.3),
      `${solid(Sketch.STEEL)} fill-rule="evenodd"`,
    ) +
    B(stub(end + 3, -20, end + 13, 20, ["top", "bottom"]));
  return {
    shapes:
      B(stub(-10, -20, 0, 20, ["top", "bottom"])) +
      Sketch.group(` class="${CORE}"`, core) +
      F(Sketch.plate(0, -7.5, 6, 15, 1)) +
      F({
        d: Sketch.rounded(L / 2 + 6, 0, L, 2 * r, 2),
        lit: `M8 ${n(-r + 0.6)}H${L + 4}`,
      }) +
      F(Sketch.plate(L + 4, -r - 0.8, 3, 2 * r + 1.6, 0.6)) +
      F(Sketch.plate(9, r - 0.4, 5, 3.4, 0.6)),
    x0: -10.5,
    x1: end + 13.5 + TRAVEL,
    y0: -20.5,
    y1: 20.5,
    handles: [["1", "bottom", [11.5, r + 3]]],
  };
};

/**
 * drum draws a part of radius r that turns on a shaft along x, seen from the side: its
 * face, width wide, and n ridges that pass over it and behind it, each len long.
 */
const drum = (count: number, r: number, len: number, width: number): string => {
  let [back, front] = ["", ""];
  for (let k = 0; k < count; k++) {
    const b = (k * 2 * Math.PI) / count;
    const th = Math.abs(Math.sin(b)) * 0.45 + 0.2;
    const y = r * Math.cos(b);
    const d = `M${n(-len / 2)} ${n(y - th)}H${n(len / 2)}V${n(y + th)}H${n(-len / 2)}Z`;
    if (Math.sin(b) > 0) front += d;
    else back += d;
  }
  return (
    Sketch.fill(back, Sketch.KEY, undefined, ' opacity="0.65"') +
    path(Sketch.rounded(0, 0, width, 2 * r, 1), solid(Sketch.STEEL)) +
    Sketch.fill(front, Sketch.KEY)
  );
};

/**
 * speed draws a magnetic pickup over a tone wheel on a shaft along x at 0. The wheel's
 * teeth pass under the pickup as the shaft turns.
 */
const speed = (): Sketch.Sketch => {
  const r = 14;
  const tip = -r - 1.8;
  return {
    shapes:
      B(stub(-24, -4, 24, 4, ["left", "right"])) +
      drum(10, r, 6.6, 8) +
      F(Sketch.plate(-2.6, tip - 18, 5.2, 18, 1)) +
      Sketch.fill(Sketch.rounded(0, tip - 0.8, 3.6, 1.6, 0.6), GRILLE) +
      F(
        Sketch.plate(-4.4, tip - 8, 8.8, 2.8, 0.6),
        Sketch.plate(-4.4, tip - 13, 8.8, 2.8, 0.6),
      ),
    x0: -24.5,
    x1: 24.5,
    y0: tip - 18.5,
    y1: r + 0.5,
    handles: [["1", "top", [0, tip - 18]]],
  };
};

/**
 * torque draws a torque flange between two shaft ends at x ±10. Its rotor turns with
 * the shafts. The stator over it holds the connector.
 */
const torque = (): Sketch.Sketch => {
  const r = 15;
  return {
    shapes:
      B(stub(-30, -4, -9, 4, ["left"]), stub(9, -4, 30, 4, ["right"])) +
      F(Sketch.plate(-10, -10, 3.4, 20, 0.8), Sketch.plate(6.6, -10, 3.4, 20, 0.8)) +
      drum(8, r, 9, 13) +
      F({ d: Sketch.rounded(0, -r - 4.6, 20, 6, 1.6), lit: `M-8 ${-r - 7}H8` }) +
      F(Sketch.plate(-2.4, -r - 10.2, 4.8, 3.2, 0.6)),
    x0: -30.5,
    x1: 30.5,
    y0: -r - 10.7,
    y1: r + 0.5,
    handles: [["1", "top", [0, -r - 10.2]]],
  };
};

/**
 * current draws a current sensor's core around a power wire along x: a tilted ring
 * that the wire threads through, and the head over it. The wire passes behind the ring
 * on the left and in front of it on the right.
 */
const current = (): Sketch.Sketch => {
  const [rx, ry, ix, iy] = [7, 13, 3.2, 9];
  const reach = rx + 3;
  const gap = WIRE / 2 + 1.2;
  const core =
    `M${-rx} 0A${rx} ${ry} 0 1 0 ${rx} 0A${rx} ${ry} 0 1 0 ${-rx} 0Z` +
    `M${-ix} 0A${ix} ${iy} 0 1 1 ${ix} 0A${ix} ${iy} 0 1 1 ${-ix} 0Z`;
  const lit = -(ry - 0.6) * Math.sqrt(1 - (4.6 / (rx - 0.6)) ** 2);
  const wire: Sketch.StrokeOptions = { cap: "butt", className: WIRE_CLASS };
  return {
    shapes:
      Sketch.stroke(`M${-reach} 0H${reach}`, Sketch.COLOR, WIRE, wire) +
      F(Sketch.plate(-4.2, -ry - 5.4, 8.4, 6.4, 1.2)) +
      path(core, `${solid(Sketch.STEEL)} fill-rule="evenodd"`) +
      Sketch.stroke(
        `M-4.6 ${n(lit)}A${rx - 0.6} ${ry - 0.6} 0 0 1 4.6 ${n(lit)}`,
        Sketch.STEEL.lit,
        1,
      ) +
      Sketch.fill(
        `M${n(ix - 0.4)} ${n(-gap)}H${n(rx + 0.8)}V${n(gap)}H${n(ix - 0.4)}Z`,
        Sketch.GROUND,
      ) +
      Sketch.stroke(`M${n(ix - 1)} 0H${reach}`, Sketch.COLOR, WIRE, wire),
    x0: -reach,
    x1: reach,
    y0: -ry - 5.9,
    y1: ry + 0.5,
    handles: [
      ["1", "left", [-reach, 0]],
      ["2", "right", [reach, 0]],
      ["3", "top", [0, -ry - 5.4]],
    ],
  };
};

/**
 * voltage draws a voltage transducer between two power wires: a module whose leads
 * land on the positive wire above and the negative wire below.
 */
const voltage = (): Sketch.Sketch => {
  const [w, h] = [24, 18];
  return {
    shapes:
      F(
        Sketch.plate(-3.6, -h / 2 - 3, 7.2, 3.6, 0.8),
        Sketch.plate(-3.6, h / 2 - 0.6, 7.2, 3.6, 0.8),
      ) +
      F(Sketch.plate(w / 2 - 0.6, -2.6, 4, 5.2, 0.8)) +
      F({
        d: Sketch.rounded(0, 0, w, h, 2),
        lit: `M${n(-w / 2 + 2)} ${n(-h / 2 + 0.6)}H${n(w / 2 - 2)}`,
      }) +
      Sketch.stroke("M-7.5 -4.5H-3.5M-5.5 -6.5V-2.5M-7.5 4.5H-3.5", Sketch.REST, 1, {
        cap: "butt",
      }),
    x0: -w / 2 - 0.5,
    x1: w / 2 + 3.9,
    y0: -h / 2 - 3.5,
    y1: h / 2 + 3.5,
    handles: [
      ["1", "top", [0, -h / 2 - 3]],
      ["2", "bottom", [0, h / 2 + 3]],
      ["3", "right", [w / 2 + 3.4, 0]],
    ],
  };
};

/**
 * TAG is the radius of the face of a round bubble, where the node's label sits: room
 * for a tag such as "PT 101" at the default label size.
 */
const TAG = 27;

/** Host is the shape of a bubble's housing and face, by where its function lives. */
interface Host {
  housing: Sketch.Shape;
  face: string;
  /** half is half the width and half the height of the housing. */
  half: [w: number, h: number];
  /** line is a line across the face, for a function on the main panel. */
  line?: string;
}

const hexagon = (w: number, h: number): string =>
  `M${n(-w)} 0L${n(-w / 2)} ${n(-h)}H${n(w / 2)}L${n(w)} 0L${n(w / 2)} ${n(h)}` +
  `H${n(-w / 2)}Z`;

/** lens is the lit upper arc of a round housing of radius r. */
const lens = (r: number): string =>
  `M${n(-0.69 * r)} ${n(-0.72 * r)}A${n(r)} ${n(r)} 0 0 1 ${n(0.69 * r)} ` +
  `${n(-0.72 * r)}`;

/**
 * HOSTS are the shapes of a bubble as ISA 5.1 draws them: a circle in the field, a line
 * across it on the main panel, a circle in a square in a shared control system (DCS or
 * PLC), a hexagon in a computer, and a diamond in a square in a safety system. Each is
 * the transmitter head's housing, grown to hold the tag.
 */
const HOSTS = {
  field: {
    housing: { d: ring(0, 0, TAG + 3), lit: lens(TAG + 2.4) },
    face: ring(0, 0, TAG),
    half: [TAG + 3, TAG + 3],
  },
  panel: {
    housing: { d: ring(0, 0, TAG + 3), lit: lens(TAG + 2.4) },
    face: ring(0, 0, TAG),
    half: [TAG + 3, TAG + 3],
    // The line runs under the tag, which the label holds on one line.
    line: `M${-TAG + 5} 13H${TAG - 5}`,
  },
  dcs: {
    housing: {
      d: Sketch.rounded(0, 0, 2 * TAG + 8, 2 * TAG + 8, 3),
      lit: `M${-TAG} ${-TAG - 3.4}H${TAG}`,
    },
    face: ring(0, 0, TAG + 0.5),
    half: [TAG + 4, TAG + 4],
  },
  computer: {
    housing: {
      d: hexagon(TAG + 6, TAG + 3),
      lit: `M${n(-(TAG + 6) / 2 + 0.9)} ${-TAG - 2.4}H${n((TAG + 6) / 2 - 0.9)}`,
    },
    face: hexagon(TAG + 3, TAG + 0.2),
    half: [TAG + 6, TAG + 3],
  },
  // A diamond holds less than a circle of its size, so the safety bubble is larger.
  sis: {
    housing: {
      d: Sketch.rounded(0, 0, 2 * TAG + 27, 2 * TAG + 27, 3),
      lit: `M${-TAG - 9.5} ${-TAG - 12.9}H${TAG + 9.5}`,
    },
    face: `M0 ${-TAG - 12}L${TAG + 12} 0L0 ${TAG + 12}L${-TAG - 12} 0Z`,
    half: [TAG + 13.5, TAG + 13.5],
  },
} as const satisfies Record<string, Host>;

/**
 * bubble draws the tag form of an instrument, shaped by where its function lives. The
 * node's label sits on its face. A line from a tap meets a field bubble at handle 1.
 */
const bubble = (host: keyof typeof HOSTS) => (): Sketch.Sketch => {
  const h: Host = HOSTS[host];
  const [w, v] = h.half;
  return {
    shapes:
      F(h.housing) +
      Sketch.fill(h.face, Sketch.GROUND) +
      (h.line == null ? "" : Sketch.stroke(h.line, Sketch.REST, 1, { cap: "butt" })),
    x0: -w - 0.5,
    x1: w + 0.5,
    y0: -v - 0.5,
    y1: v + 0.5,
    handles: [
      ["1", "bottom", [0, v]],
      ["2", "top", [0, -v]],
      ["3", "left", [-w, 0]],
      ["4", "right", [w, 0]],
    ],
  };
};

const FIXED = {
  fieldBubble: bubble("field"),
  panelBubble: bubble("panel"),
  dcsBubble: bubble("dcs"),
  computerBubble: bubble("computer"),
  sisBubble: bubble("sis"),
  analyzer,
  proximity,
  gas,
  flame,
  load,
  strain,
  accel,
  lvdt,
  speed,
  torque,
  current,
  voltage,
} as const satisfies Record<string, () => Sketch.Sketch>;

/** FixedKindName names a kind of sensor that keeps one size. */
export type FixedKindName = keyof typeof FIXED;

/** Behavior names what a sensor shows: the value it reads, or its contact. */
export type Behavior = "reading" | "contact";

/** VALUE is the key of the number state that holds the value a sensor reads. */
const VALUE = "value";

const READING_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

const when = (value: number): schematic.symbol.Condition => ({
  type: "equals",
  state: "active",
  values: [value],
});

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of a sensor whose drawing is shapes, width wide.
 * Each part takes the looks of its role: a display fills with the value, an impulse
 * tube and a wire take the node's color, a core moves with the value, and a contact
 * shows its state.
 */
const looksOf = (
  shapes: string,
  width: number,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(Custom.SOLID)) {
    parts.push(part("solid", "Solid", Custom.SOLID));
    looks.push({ key: "solid", part: "solid", fill: Custom.NODE });
  }
  if (has(TUBE_CLASS)) {
    parts.push(part("tube", "Impulse tubes", TUBE_CLASS));
    looks.push({ key: "tube", part: "tube", stroke: Custom.NODE });
  }
  if (has(WIRE_CLASS)) {
    parts.push(part("wire", "Wire", WIRE_CLASS));
    looks.push({ key: "wire", part: "wire", stroke: Custom.NODE });
  }
  if (has(READING)) {
    parts.push(part("reading", "Reading", READING));
    looks.push({
      key: "reading",
      part: "reading",
      stroke: Custom.NODE,
      motion: { type: "level", state: VALUE, side: "left" },
    });
  }
  if (has(CORE)) {
    parts.push(part("core", "Core", CORE));
    const travel = TRAVEL / width;
    looks.push({
      key: "core",
      part: "core",
      motion: {
        type: "move",
        state: VALUE,
        from: { x: -n(travel * 1e4) / 1e4, y: 0 },
        to: { x: n(travel * 1e4) / 1e4, y: 0 },
      },
    });
  }
  if (has(CONTACT)) {
    parts.push(
      part("contact", "Contact", CONTACT),
      part("open", "Open blade", OPEN),
      part("closed", "Closed blade", CLOSED),
    );
    looks.push(
      { key: "contact", part: "contact", stroke: Custom.ENTRY },
      { key: "open", part: "open", when: when(1), hidden: true },
      { key: "closed", part: "closed", when: when(0), hidden: true },
    );
  }
  if (has(LIGHT)) {
    parts.push(part("light", "Light", LIGHT));
    looks.push({ key: "light", part: "light", when: when(1), fill: Custom.ENTRY });
  }
  return { parts, looks };
};

const build = (
  laid: Sketch.Layout,
  shapes: string,
  behavior: Behavior,
): schematic.symbol.Spec =>
  Sketch.createBuiltin(laid, {
    ...(behavior === "contact"
      ? { family: "contact" }
      : { states: READING_STATES, interactions: [] }),
    ...looksOf(shapes, laid.width),
  });

/** Each impulse tube ends at its own handle. A pipe meets the bend at full width,
 * then narrows to the tube as the bend turns up. A connection meets the tube as is. */
export const differential = (ports: readonly Sketch.Port[]): Custom.Sized => {
  const [half, xi, shoulder] = [20.7, 6, 3.5];
  const frame = { dimensions: { width: 2 * half, height: 108 } };
  // Keep the block and bends clear of the widest pipe at the shortest height.
  const minHeight = 24;
  const minSpacing = 34;
  const size = (config?: schematic.SymbolNodeConfig) => ({
    height: Math.max(minHeight, config?.mountingHeight ?? 28),
    spacing: Math.max(minSpacing, config?.portSpacing ?? 2 * half),
  });
  const radius = (tube: number | undefined, px: number) =>
    tube == null ? Tube.DEFAULT_WIDTH / 2 : tube / (2 * px);
  const dimensions = (
    config: schematic.SymbolNodeConfig,
    tubes?: Custom.Tubes,
  ): Custom.Dimension[] => {
    const { height, spacing } = size(config);
    const center = frame.dimensions.height / 2;
    const a = radius(Custom.widest(tubes), Primitive.resolveScale(config.scale));
    return [
      {
        key: "mountingHeight",
        label: "Mounting height",
        value: height,
        min: minHeight,
        max: 10000,
        at: { x: half, y: center - a - height },
        axis: "y",
        multiplier: -1,
      },
      {
        key: "portSpacing",
        label: "Port spacing",
        value: spacing,
        min: minSpacing,
        max: 10000,
        at: { x: half + spacing / 2, y: center - a - 5 },
        axis: "x",
        multiplier: 2,
      },
    ];
  };
  const draw = (
    tubes?: Custom.Tubes,
    scale?: number,
    config?: schematic.SymbolNodeConfig,
  ): schematic.symbol.Spec => {
    const tube = Custom.widest(tubes);
    const px = Primitive.resolveScale(scale);
    const a = radius(tube, px);
    const { height, spacing } = size(config);
    const edge = spacing / 2;
    const y = -a - height + 9;
    const base = y - 4;
    const { outer, inner } = Tube.impulse(2 * shoulder * px);
    let legs = "";
    let walls = "";
    let bores = "";
    for (const side of [-1, 1]) {
      const width = tubes?.get(side < 0 ? "1" : "2");
      // Extend the straight section, keeping the taper and bends next to the head.
      const bend = Math.min(half, edge);
      const x = width == null ? bend - 5.7 : Math.max(11, Math.min(15, bend - 6 / px));
      const start: Point[] = [];
      if (width == null) start.push([side * edge, 0], [side * x, 0]);
      else {
        const top = -width / (2 * px) - 3;
        const taper = (half: number, radius: number, overlap: number): string => {
          const left = n(side * (x - radius / px));
          const right = n(side * (x + radius / px));
          const port = n(side * bend);
          const lap = n(side * (edge + overlap / px));
          const h = n(half / px);
          return (
            `M${lap} ${-h}H${port}Q${right} ${-h} ${right} ${n(top)}` +
            `v-1H${left}v1Q${left} ${h} ${port} ${h}H${lap}Z`
          );
        };
        // Carry the bore past the wall so antialiasing leaves no seam across the pipe.
        walls += taper(width / 2, outer / 2, 0.5);
        bores += taper(width / 2 - Tube.WALL, inner / 2, 1);
        start.push([side * x, top]);
      }
      legs += Sketch.curve(
        [...start, [side * x, y + x - xi], [side * xi, y], [side * xi, base - 1]],
        3,
      );
    }
    const shapes =
      (walls && Sketch.fill(walls, Sketch.COLOR, Custom.SOLID)) +
      Sketch.stroke(legs, Sketch.COLOR, outer, { cap: "butt", className: TUBE_CLASS }) +
      (bores && Sketch.fill(bores, Sketch.GROUND)) +
      Sketch.stroke(legs, Sketch.GROUND, inner, { cap: "butt" }) +
      F(Sketch.plate(-xi - shoulder, base - 5, 2 * (xi + shoulder), 5, 1)) +
      Sketch.head(0, base - 5, READING);
    const sketch = {
      shapes,
      x0: MARGIN - edge,
      x1: edge - MARGIN,
      y0: base - 5 - Sketch.HEAD - 0.5,
      y1: tube == null ? outer / (2 * px) : a,
    };
    return build(Sketch.layoutOnLine(sketch, ports, MARGIN), shapes, "reading");
  };
  return { frame, draw, dimensions };
};

/**
 * drawOnLine returns a sensor of kind that stands on a pipe of outer width tube. Its
 * drawing centers on the point where the pipe meets it, so the pipe runs under the
 * sensor to its center, and its handles sit on the sides that ports name.
 */
export const drawOnLine = (
  kind: LineKindName,
  ports: readonly Sketch.Port[],
  behavior: Behavior,
  tube: number = Tube.DEFAULT_WIDTH,
  scale?: number,
  length?: number,
): schematic.symbol.Spec => {
  const px = Primitive.resolveScale(scale);
  const sketch = LINE[kind](tube / (2 * px), px, length);
  const layout = Sketch.layoutOnLine(sketch, ports, MARGIN);
  if (kind === "level" && length != null) {
    // The bottom handle stays below the horn as the head rises above the flange.
    const half = FLANGE + Sketch.HEAD + 0.5 + MARGIN;
    layout.handles[0].position = { x: 0.5, y: 0.5 + half / (2 * (MARGIN - sketch.y0)) };
  }
  return build(layout, sketch.shapes, behavior);
};

/** drawFixed returns a sensor of kind, which keeps one size. */
export const drawFixed = (
  kind: FixedKindName,
  behavior: Behavior,
): schematic.symbol.Spec => {
  const sketch = FIXED[kind]();
  return build(Sketch.layout(sketch), sketch.shapes, behavior);
};
