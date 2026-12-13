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
import { Sketch } from "@/schematic/node/common/sketch";

type Point = [x: number, y: number];

const GROUND = "var(--pluto-gray-l0)";
/** KEY is the brightest ink of the theme, which a lit word draws in. */
const KEY = "var(--pluto-gray-l11)";
/** TYPE is the ink of a word printed on a face. */
const TYPE = "var(--pluto-gray-l10)";
/** REST is the ink of a plug, and of a word that reads but is not lit. */
const REST = "var(--pluto-gray-l9)";
/** QUIET is the ink of a lamp that is off, and of a word that is not chosen. */
const QUIET = "var(--pluto-gray-l7)";
/** WHITE is the glint of glass, white in both themes, as light is. */
const WHITE = "var(--pluto-white)";
const SANS = "var(--pluto-font-family)";
const MONO = "var(--pluto-code-font-family)";

/** LAMPS are the colors of lit lamps: green, amber, and red, as IEC 60073 sets. */
const LAMPS = {
  green: "var(--pluto-success-z)",
  amber: "var(--pluto-warning-z)",
  red: "var(--pluto-error-p1)",
} as const;

type Lamp = keyof typeof LAMPS;

/** SAFETY are the paints of safety devices, the same in both themes as paint is: the
 * red of an emergency stop on safety yellow (ISO 13850 and IEC 60204-1), with the
 * shade and shine of each, and the print on a yellow face. */
const SAFETY = {
  red: "#d73431",
  shade: "#982624",
  shine: "#e9a09e",
  yellow: "#ceaa2e",
  glint: "#e3d193",
  print: "#382f11",
} as const;

/** MODULE paints the face of a module in a chassis, a step lighter than its frame. */
const MODULE: Required<Sketch.Steel> = {
  fill: "var(--pluto-gray-l5)",
  edge: "var(--pluto-gray-l7)",
  lit: "var(--pluto-gray-l9)",
};

/** BACK paints the steel behind, such as a DIN rail, darker than the steel in front. */
const BACK: Sketch.Steel = {
  fill: "var(--pluto-gray-l2)",
  edge: "var(--pluto-gray-l4)",
};

/** STEM paints a part with no lit edge to show, such as the stem of a button. */
const STEM: Sketch.Steel = { fill: Sketch.STEEL.fill, edge: Sketch.STEEL.edge };

/** ON marks what shows only while a device is on: lit lamps, lit words, and the
 * position a device takes while on. */
const ON = "pluto-control__on";
/** OFF marks what shows only while a device is off. */
const OFF = "pluto-control__off";
/** GLASS marks the glass of a light, tinted in the color of its state. */
const GLASS = "pluto-control__glass";
/** GLOW marks the glass of a light that glows in the color of its state while on. */
const GLOW = "pluto-control__glow";

/** TIERS are the lamps of a stack light from the top down, each with the state that
 * lights it. */
const TIERS = [
  { key: "red", name: "Red", lamp: "red" },
  { key: "amber", name: "Amber", lamp: "amber" },
  { key: "green", name: "Green", lamp: "green" },
] as const satisfies Array<{ key: string; name: string; lamp: Lamp }>;

const tierClass = (key: string): string => `pluto-control__${key}`;

const n = (v: number): number => Math.round(v * 100) / 100;

/** box is a rectangle with its top left at (x, y), with corners of radius r. */
const box = (x: number, y: number, w: number, h: number, r: number = 0): string =>
  Sketch.rounded(x + w / 2, y + h / 2, w, h, Math.min(r, w / 2, h / 2));

/** dot is a circle of radius r at (x, y). */
const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** path draws d with attrs, each of which has a leading space. */
const path = (d: string, attrs: string): string => `<path d="${d}"${attrs} />`;

/** circle draws a circle of radius r at the origin with attrs. */
const circle = (r: number, attrs: string): string => `<circle r="${n(r)}"${attrs} />`;

/** edged is the attributes of a shape filled in c and edged in e, w wide. extra holds
 * more attributes, each with a leading space. */
const edged = (c: string, e: string, w: number, extra: string = ""): string =>
  ` fill="${c}" stroke="${e}" stroke-width="${n(w)}" stroke-linejoin="round"${extra}`;

/** show wraps body in a group of the class, which shows only in one state. */
const show = (className: string, body: string): string =>
  Sketch.group(` class="${className}"`, body);

/** faded fills d in the color c at opacity. */
const faded = (d: string, c: string, opacity: number, className?: string): string =>
  Sketch.fill(d, c, className, ` fill-opacity="${opacity}"`);

interface WordOptions {
  size: number;
  color: string;
  anchor?: "start" | "middle" | "end";
  /** mono sets the word in the code face, as a display shows it. Else it is in the
   * sans face, spaced out, as a printed legend is. */
  mono?: boolean;
}

/**
 * word sets s at (x, y), centered on y. Words on a device are part of its face, so
 * they keep their own type. The theme styles every text, so a word sets its color and
 * type in its own style, which outranks the theme's.
 */
const word = (
  x: number,
  y: number,
  s: string,
  { size, color, anchor = "start", mono = true }: WordOptions,
): string => {
  const face = mono
    ? `font-family: ${MONO}; font-variant-numeric: tabular-nums`
    : `font-family: ${SANS}; letter-spacing: 0.08em`;
  const style =
    `fill: ${color}; font-size: ${size}px; font-weight: ${mono ? 500 : 600}; ` +
    `line-height: 1; ${face}`;
  return (
    `<text x="${n(x)}" y="${n(y)}" stroke="none" text-anchor="${anchor}" ` +
    `dominant-baseline="middle" style="${style}">${s}</text>`
  );
};

/** lit is a word that reads in REST while its device is off and in KEY while on. */
const lit = (x: number, y: number, s: string, options: Omit<WordOptions, "color">) =>
  word(x, y, s, { ...options, color: REST }) +
  show(ON, word(x, y, s, { ...options, color: KEY }));

/** Lit names the lamps of a device that light, and when: while it is on, or off. */
interface Lit {
  at: Point[];
  lamp?: Lamp;
  when?: typeof ON | typeof OFF;
}

/**
 * lamps draws lamps of radius r at each point, dark while off, and then each set in
 * lit in its color while its device is on, or off.
 */
const lamps = (at: Point[], sets: Lit[], r: number = 1.3): string =>
  Sketch.fill(at.map(([x, y]) => dot(x, y, r)).join(""), QUIET) +
  sets
    .map(({ at: points, lamp = "green", when = ON }) =>
      Sketch.fill(points.map(([x, y]) => dot(x, y, r)).join(""), LAMPS[lamp], when),
    )
    .join("");

/** Jack is a socket cut into an edge of the steel, and the plug in it. */
interface Jack {
  hole: string;
  plug: string;
}

/** jack is a socket w wide and d deep at (x, y) in the edge of the steel on side,
 * with a plug in it. */
const jack = (
  x: number,
  y: number,
  side: location.Outer,
  w: number = 6,
  d: number = 5,
): Jack => {
  switch (side) {
    case "left":
      return {
        hole: box(x - 0.5, y - w / 2, d + 0.5, w, 0.8),
        plug: box(x, y - w / 2 + 1.3, d - 1.5, w - 2.6, 0.5),
      };
    case "right":
      return {
        hole: box(x - d, y - w / 2, d + 0.5, w, 0.8),
        plug: box(x - d + 1.5, y - w / 2 + 1.3, d - 1.5, w - 2.6, 0.5),
      };
    case "top":
      return {
        hole: box(x - w / 2, y - 0.5, w, d + 0.5, 0.8),
        plug: box(x - w / 2 + 1.3, y, w - 2.6, d - 1.5, 0.5),
      };
    case "bottom":
      return {
        hole: box(x - w / 2, y - d, w, d + 0.5, 0.8),
        plug: box(x - w / 2 + 1.3, y - d + 1.5, w - 2.6, d - 1.5, 0.5),
      };
  }
};

/** jacks cuts each jack into the steel and draws its plug, in two paths. */
const jacks = (...all: Jack[]): string =>
  Sketch.fill(all.map((j) => j.hole).join(""), GROUND) +
  Sketch.fill(all.map((j) => j.plug).join(""), REST);

const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/** MARGIN is the room around a drawing for half its widest stroke. */
const MARGIN = 1;

const sketch = (
  shapes: string,
  [x0, y0, x1, y1]: [number, number, number, number],
  handles: Sketch.Handle[],
): Sketch.Sketch => ({
  shapes,
  x0: x0 - MARGIN,
  y0: y0 - MARGIN,
  x1: x1 + MARGIN,
  y1: y1 + MARGIN,
  handles,
});

// ---- Control and DAQ hardware

const CHASSIS = { end: 16, pitch: 11.5, cap: 4, h: 38, slots: 8, modules: 5 };

/**
 * chassis draws a DAQ chassis from the front: a frame with a controller end and its
 * slots, five of eight holding a module with its connector and status lamp. Data
 * enters on the left and power from below.
 */
const chassis = (): Sketch.Sketch => {
  const { end, pitch, cap, h, slots, modules } = CHASSIS;
  const w = end + slots * pitch + cap;
  const [x0, y0] = [-w / 2, -h / 2];
  const at = Array.from({ length: slots }, (_, i) => x0 + end + i * pitch);
  const filled = at.slice(0, modules);
  const status: Point[] = [
    [x0 + 6, y0 + 7],
    ...filled.map((x): Point => [x + pitch / 2, y0 + 8.5]),
  ];
  const screws = filled
    .flatMap((x) => [0, 1, 2, 3].map((k) => dot(x + pitch / 2, y0 + 16 + k * 4.5, 0.7)))
    .join("");
  const data = jack(x0, 2.5, "left");
  const power = jack(x0 + 8.5, y0 + h, "bottom");
  const shapes =
    F(Sketch.plate(x0, y0, w, h, 3)) +
    jacks(data, power) +
    Sketch.fill(
      at.map((x) => box(x + 0.5, y0 + 3, pitch - 1, h - 6, 1)).join(""),
      GROUND,
    ) +
    Sketch.paint(
      MODULE,
      ...filled.map((x) => Sketch.plate(x + 1, y0 + 3.5, pitch - 2, h - 7, 1)),
    ) +
    Sketch.fill(
      filled.map((x) => box(x + pitch / 2 - 2.2, y0 + 13, 4.4, h - 19, 1)).join(""),
      GROUND,
    ) +
    Sketch.fill(screws, MODULE.lit) +
    lamps(status, [{ at: status }]);
  return sketch(
    shapes,
    [x0 - 0.5, y0, -x0, y0 + h + 0.5],
    [
      ["1", "left", [x0, 2.5]],
      ["2", "bottom", [x0 + 8.5, y0 + h]],
    ],
  );
};

const MOD = { w: 26, top: 20, pitch: 8, channels: 8 };

/**
 * module draws a DAQ module from the front: a status lamp and its type, then a
 * terminal for each channel, its wire, and a lamp that lights while the module runs.
 */
const module = (): Sketch.Sketch => {
  const { w, top, pitch, channels } = MOD;
  const h = top + (channels - 1) * pitch + 8;
  const [x0, y0] = [-w / 2, -h / 2];
  const ys = Array.from({ length: channels }, (_, i) => y0 + top + i * pitch);
  const at: Point[] = [[x0 + 6, y0 + 7.5], ...ys.map((y): Point => [x0 + 17, y])];
  const shapes =
    Sketch.paint(MODULE, Sketch.plate(x0, y0, w, h, 2.5)) +
    word(x0 + w - 4.5, y0 + 7.8, "AI", { size: 7.5, color: TYPE, anchor: "end" }) +
    Sketch.fill(box(x0 + 3, y0 + 14, w - 6, h - 17, 1.5), GROUND) +
    Sketch.stroke(
      ys.map((y) => `M${n(x0)} ${n(y)}H${n(x0 + 5.6)}`).join(""),
      REST,
      1.5,
    ) +
    Sketch.stroke(ys.map((y) => dot(x0 + 8, y, 2.1)).join(""), Sketch.STEEL.lit, 1.1) +
    lamps(at, [{ at }]);
  return sketch(
    shapes,
    [x0 - 0.75, y0, -x0, -y0],
    ys.map((y, i): Sketch.Handle => [String(i + 1), "left", [x0, y]]),
  );
};

const PLC = {
  h: 54,
  psu: [-42.5, 14],
  cpu: [-27.5, 28],
  io: [1.5, 15.5, 29.5],
  ioWidth: 13,
} as const;

/**
 * plc draws a PLC on its DIN rail: a power supply, the CPU with its mode display and
 * lamps, and three I/O modules. Their point lamps stay dark, since they would show the
 * states of points the PLC's own state does not hold.
 */
const plc = (): Sketch.Sketch => {
  const { h, psu, cpu, io, ioWidth } = PLC;
  const y0 = -h / 2;
  const [px, pw] = psu;
  const [cx, cw] = cpu;
  const rail =
    Sketch.paint(BACK, Sketch.plate(-48, -4, 96, 8, 1)) +
    Sketch.stroke("M-48 -1.5H48M-48 1.5H48", Sketch.STEEL.edge, 0.8);
  const steel = F(
    Sketch.plate(px, y0, pw, h, 1.5),
    Sketch.plate(cx, y0, cw, h, 1.5),
    ...io.map((x) => Sketch.plate(x, y0, ioWidth, h, 1.5)),
  );
  const panels =
    box(px + 3, y0 + 28, pw - 6, 18, 1) +
    box(cx + 3, y0 + 4, cw - 6, 11, 1.5) +
    box(cx + cw - 7, y0 + 19, 4, 10, 2) +
    io.map((x) => box(x + 2.5, y0 + 23, ioWidth - 5, 28, 1)).join("");
  const screws = io
    .flatMap((x) =>
      [0, 1, 2, 3, 4].map((i) => dot(x + ioWidth / 2, y0 + 27 + i * 5, 1.4)),
    )
    .join("");
  const points = io.flatMap((x) =>
    Array.from({ length: 8 }, (_, i): Point => [
      x + 4 + (i % 2) * 5,
      y0 + 6 + Math.floor(i / 2) * 4,
    ]),
  );
  const run: Point[] = [
    [px + pw / 2, y0 + 7],
    [cx + 5.5, y0 + 21],
  ];
  const shapes =
    rail +
    steel +
    Sketch.fill(panels, GROUND) +
    jacks(
      jack(px + pw / 2, y0 + h, "bottom", 6, 4),
      jack(cx + cw / 2, y0 + h, "bottom", 8, 7),
    ) +
    Sketch.stroke(screws, MODULE.lit, 0.9) +
    lit(cx + cw / 2, y0 + 9.8, "RUN", { size: 7.5, anchor: "middle" }) +
    word(cx + 9, y0 + 21.2, "RUN", { size: 5.5, color: REST }) +
    word(cx + 9, y0 + 27.2, "ERR", { size: 5.5, color: REST }) +
    Sketch.fill(points.map(([x, y]) => dot(x, y, 1)).join(""), QUIET) +
    lamps([...run, [cx + 5.5, y0 + 27]], [{ at: run }]);
  return sketch(
    shapes,
    [-48, y0, 48, -y0 + 0.5],
    [
      ["1", "bottom", [px + pw / 2, -y0]],
      ["2", "bottom", [cx + cw / 2, -y0]],
      ...io.map((x, i): Sketch.Handle => [
        String(i + 3),
        "bottom",
        [x + ioWidth / 2, -y0],
      ]),
    ],
  );
};

const NODE = { h: 50, x: -32, w: 22, slice: 6, slices: 6, cap: 4.5 };

/**
 * remote draws a remote I/O node on its rail: a bus coupler with its lamps, its
 * state, and its data ports in and out, then thin I/O terminals and an end cap. Each
 * terminal's run lamp lights while the node runs, and its point lamp stays dark.
 */
const remote = (): Sketch.Sketch => {
  const { h, x, w, slice, slices, cap } = NODE;
  const y0 = -h / 2;
  const sx = Array.from({ length: slices }, (_, i) => x + w + 1 + i * slice);
  const end = x + w + 1 + slices * slice;
  const center = (s: number): number => s + (slice - 0.6) / 2;
  const run: Point[] = [
    [x + 6, y0 + 6],
    [x + 16, y0 + 6],
    ...sx.map((s): Point => [center(s), y0 + 5]),
  ];
  const shapes =
    F(
      Sketch.plate(x, y0, w, h, 1.5),
      ...sx.map((s) => Sketch.plate(s, y0, slice - 0.6, h, 1)),
      Sketch.plate(end, y0, cap, h, 1),
    ) +
    Sketch.fill(
      box(x + 4, y0 + 12, w - 8, 6, 1) +
        sx.map((s) => box(center(s) - 1.4, y0 + 14, 2.8, h - 18, 1)).join(""),
      GROUND,
    ) +
    jacks(jack(x, -2, "left", 7, 8), jack(x, 9, "left", 7, 8)) +
    lit(x + w / 2, y0 + 15.2, "OP", { size: 5.5, anchor: "middle" }) +
    lamps(
      [...run, [x + 11, y0 + 6], ...sx.map((s): Point => [center(s), y0 + 9])],
      [{ at: run }],
    );
  return sketch(
    shapes,
    [x - 0.5, y0, end + cap, -y0],
    [
      ["1", "left", [x, -2]],
      ["2", "left", [x, 9]],
    ],
  );
};

const SWITCH = { w: 84, h: 20, pitch: 9, ports: 8 };

/** network draws an Ethernet switch from the front: a power lamp, and its ports, each
 * with a plug and a link lamp that lights while the switch runs. */
const network = (): Sketch.Sketch => {
  const { w, h, pitch, ports } = SWITCH;
  const [x0, y0] = [-w / 2, -h / 2];
  const xs = Array.from({ length: ports }, (_, i) => (i - (ports - 1) / 2) * pitch);
  const at: Point[] = [[x0 + 4, y0 + 5], ...xs.map((x): Point => [x, y0 + 5])];
  const shapes =
    F(Sketch.plate(x0, y0, w, h, 2.5)) +
    jacks(...xs.map((x) => jack(x, -y0, "bottom", 7, 7.5))) +
    lamps(at, [{ at }]);
  return sketch(
    shapes,
    [x0, y0, -x0, -y0 + 0.5],
    xs.map((x, i): Sketch.Handle => [String(i + 1), "bottom", [x, -y0]]),
  );
};

const SERVICES = ["CORE", "DRIVER"];

/** computer draws a workstation: a monitor on its stand, whose screen lists the
 * services it runs, each with a lamp that lights while it runs. */
const computer = (): Sketch.Sketch => {
  const ys = SERVICES.map((_, i) => -12.5 + i * 9);
  const at = ys.map((y): Point => [-19.5, y]);
  const shapes =
    F(Sketch.plate(-3.5, 11, 7, 9, 0.5), Sketch.plate(-14, 20, 28, 3.5, 1.5)) +
    F(Sketch.plate(-30, -24, 60, 36, 2.5)) +
    Sketch.fill(box(-27.5, -21.5, 55, 31, 1.2), GROUND) +
    SERVICES.map((s, i) => lit(-15, ys[i] + 0.3, s, { size: 6.5, mono: false })).join(
      "",
    ) +
    lamps(at, [{ at }]);
  return sketch(shapes, [-30, -24, 30, 23.5], [["1", "right", [14, 21.75]]]);
};

// ---- Safety

/**
 * estop draws an emergency stop from the side: a red mushroom head over a yellow
 * collar, on a steel box. Released, the head stands high and shows a green band on
 * its stem. Pressed, it latches down onto the collar.
 */
const estop = (): Sketch.Sketch => {
  const head = (hb: number, released: boolean): string =>
    Sketch.paint(STEM, { d: box(-4.5, hb, 9, -3 - hb, 0.5) }) +
    (released ? Sketch.fill(box(-4.5, hb + 2, 9, 2.6, 0.4), LAMPS.green) : "") +
    Sketch.fill(box(-12.5, hb - 2.6, 25, 2.6, 1), SAFETY.shade) +
    Sketch.fill(
      `M-12.5 ${n(hb - 2.2)}A12.5 8.5 0 0 1 12.5 ${n(hb - 2.2)}Z`,
      SAFETY.red,
    ) +
    Sketch.stroke(
      `M-8.6 ${n(hb - 7.6)}A10 6.5 0 0 1 2.5 ${n(hb - 10.3)}`,
      SAFETY.shine,
      1.1,
    );
  const shapes =
    F(Sketch.plate(-15, 0, 30, 19, 2.5)) +
    Sketch.fill(box(-14, -3, 28, 3.2, 1), SAFETY.yellow) +
    Sketch.stroke("M-12.6 -2.5H12.6", SAFETY.glint, 0.8) +
    show(OFF, head(-12, true)) +
    show(ON, head(-5, false));
  return sketch(
    shapes,
    [-15, -22.7, 15, 19],
    [
      ["1", "left", [-15, 10]],
      ["2", "right", [15, 10]],
    ],
  );
};

const DIAMOND = "M0 -13L13 0L0 13L-13 0Z";

/** interlock draws the ISA 5.1 logic diamond with an I. It is lit while the interlock
 * permits, and dims while it trips. */
const interlock = (): Sketch.Sketch => {
  const mark = (c: string): string =>
    word(0, 0.6, "I", { size: 11, color: c, anchor: "middle", mono: false });
  const shapes =
    path(DIAMOND, edged(GROUND, REST, 1.5)) +
    mark(REST) +
    show(OFF, Sketch.stroke(DIAMOND, KEY, 1.5) + mark(KEY));
  return sketch(
    shapes,
    [-13.75, -13.75, 13.75, 13.75],
    [
      ["1", "left", [-13, 0]],
      ["2", "top", [0, -13]],
      ["3", "right", [13, 0]],
    ],
  );
};

const TIER = { w: 16, h: 11 };

/** mount draws the base, pole, and foot that a stack light stands on. */
const mount = (): string =>
  F(
    Sketch.plate(-8.5, -4, 17, 3, 1),
    Sketch.plate(-2, -1, 4, 15, 0.5),
    Sketch.plate(-8, 14, 16, 4, 1.5),
  );

/** lens is the glass of a tier whose top is at y. */
const lens = (y: number): string => box(-TIER.w / 2, y, TIER.w, TIER.h, 0.5);

/** glint is the highlight on the glass of a tier whose top is at y. */
const glint = (y: number): string =>
  faded(box(-5, y + 2, 2.6, TIER.h - 4, 1.3), WHITE, 0.6);

/** cap draws the cap of a stack light whose top tier's top is at y0, and the seams
 * at the given heights between its tiers. */
const cap = (y0: number, seams: number[] = []): string =>
  F(
    ...seams.map((y) =>
      Sketch.plate(-TIER.w / 2 - 0.6, y - 0.8, TIER.w + 1.2, 1.6, 0.5),
    ),
    Sketch.plate(-TIER.w / 2, y0 - 4.5, TIER.w, 5, 2),
  );

/**
 * stack draws a stack light: a cap, red, amber, and green tiers from the top down, a
 * base, a pole, and a foot. Each tier binds a state of its own. A lit tier glows in its
 * color, and a dark one shows its tinted glass.
 */
const stack = (): Sketch.Sketch => {
  const y0 = -4 - TIERS.length * TIER.h;
  const ys = TIERS.map((_, i) => y0 + i * TIER.h);
  const shapes =
    mount() +
    Sketch.fill(ys.map(lens).join(""), GROUND) +
    TIERS.map(({ lamp }, i) => faded(lens(ys[i]), LAMPS[lamp], 0.4)).join("") +
    TIERS.map(({ key, lamp }, i) =>
      show(tierClass(key), Sketch.fill(lens(ys[i]), LAMPS[lamp]) + glint(ys[i])),
    ).join("") +
    cap(y0, ys.slice(1));
  return sketch(
    shapes,
    [-TIER.w / 2 - 0.6, y0 - 4.5, TIER.w / 2 + 0.6, 18],
    [["1", "bottom", [0, 18]]],
  );
};

/**
 * light draws one tier of a stack light, on its pole: a signal light of one color.
 * Its glass is tinted in the color of its state, and glows while on.
 */
const light = (): Sketch.Sketch => {
  const y0 = -4 - TIER.h;
  const shapes =
    mount() +
    Sketch.fill(lens(y0), GROUND) +
    faded(lens(y0), REST, 0.35, GLASS) +
    show(ON, Sketch.fill(lens(y0), REST, GLOW) + glint(y0)) +
    cap(y0);
  return sketch(
    shapes,
    [-8.5, y0 - 4.5, 8.5, 18],
    [
      ["1", "left", [-TIER.w / 2, y0 + TIER.h / 2]],
      ["2", "right", [TIER.w / 2, y0 + TIER.h / 2]],
      ["3", "top", [0, y0 - 4.5]],
      ["4", "bottom", [0, 18]],
    ],
  );
};

const BEACON = "M-10 4V-7A10 10 0 0 1 10 -7V4Z";
/** DARK_GLASS dims the glass of a beacon that is off. */
const DARK_GLASS = ' fill-opacity="0.3" stroke-opacity="0.55"';

/** beacon draws a rotating beacon: an amber dome on a base. While on, the dome glows
 * and its reflector shows, still until a rate can turn it. */
const beacon = (): Sketch.Sketch => {
  const amber = LAMPS.amber;
  const shapes =
    Sketch.fill(BEACON, GROUND) +
    path(BEACON, edged(amber, amber, 1.25, DARK_GLASS)) +
    show(
      ON,
      path(BEACON, edged(amber, amber, 1.25, ' fill-opacity="0.42"')) +
        faded(box(-3, -14, 6, 17, 3), WHITE, 0.55) +
        faded(dot(0, -3, 2.4), WHITE, 0.8),
    ) +
    F(Sketch.plate(-12.5, 3, 25, 9, 2.5));
  return sketch(shapes, [-12.5, -17.6, 12.5, 12], [["1", "bottom", [0, 12]]]);
};

const BELL = "M-5 -3.4C3 -3.8 8.5 -6.5 13 -11.5V11.5C8.5 6.5 3 3.8 -5 3.4Z";
/** MOUTH is the open end of a horn's bell, seen at an angle. */
const MOUTH = "M13 -11.5A2 11.5 0 0 1 13 11.5A2 11.5 0 0 1 13 -11.5Z";

/** horn draws a horn from the side: a driver, a flared bell, and a mount. While it
 * sounds, waves leave the bell's mouth and fade. */
const horn = (): Sketch.Sketch => {
  const waves = [0.85, 0.55, 0.3]
    .map((o, k) =>
      Sketch.stroke(`M${17 + k * 7} -8Q${22 + k * 7} 0 ${17 + k * 7} 8`, KEY, 1.4, {
        extra: ` stroke-opacity="${o}"`,
      }),
    )
    .join("");
  const shapes =
    F(Sketch.plate(-12.5, 6, 5, 7, 0.5), Sketch.plate(-17, 13, 14, 3, 1)) +
    F(Sketch.plate(-17, -7, 12, 14, 2), {
      d: BELL,
      lit: "M-4.4 -2.8C3 -3.2 8.2 -5.8 12.4 -10.6",
    }) +
    path(MOUTH, edged(GROUND, Sketch.STEEL.edge, 1)) +
    show(ON, waves);
  return sketch(shapes, [-17, -11.5, 34.2, 16], [["1", "left", [-17, 0]]]);
};

const tick = (deg: number): string => {
  const r = ((deg - 90) * Math.PI) / 180;
  const [c, s] = [Math.cos(r), Math.sin(r)];
  return `M${n(12.8 * c)} ${n(12.8 * s)}L${n(15.3 * c)} ${n(15.3 * s)}`;
};

/** bow is the bow of a key turned deg, with the hole through it, in the color c. */
const bow = (deg: number, c: string): string =>
  `<path d="${box(-2.6, -10.5, 5.2, 21, 2.6)}${dot(0, -7.4, 1.1)}" fill="${c}" ` +
  `fill-rule="evenodd" stroke="none" transform="rotate(${deg})" />`;

/**
 * arm draws a key switch from the front: a bezel, the key cylinder, and the key's bow,
 * turned to SAFE or ARM. The bow and the mark of the chosen side are bright. Arming is
 * an expected step, not an alarm, so it takes no alarm color.
 */
const arm = (): Sketch.Sketch => {
  const legend = (s: string, x: number, anchor: "start" | "end", c: string): string =>
    word(x, -15.5, s, { size: 6.5, color: c, anchor, mono: false });
  const shapes =
    circle(12, edged(Sketch.STEEL.fill, Sketch.STEEL.edge, 1)) +
    Sketch.stroke("M-8 -8.9A12 12 0 0 1 8 -8.9", Sketch.STEEL.lit, 1) +
    circle(8.2, edged(BACK.fill, Sketch.STEEL.edge, 0.8)) +
    Sketch.stroke(tick(-45) + tick(45), QUIET, 1.3) +
    legend("SAFE", -13.5, "end", QUIET) +
    legend("ARM", 13.5, "start", QUIET) +
    show(
      OFF,
      Sketch.stroke(tick(-45), KEY, 1.3) +
        legend("SAFE", -13.5, "end", KEY) +
        bow(-45, REST),
    ) +
    show(
      ON,
      Sketch.stroke(tick(45), KEY, 1.3) +
        legend("ARM", 13.5, "start", KEY) +
        bow(45, KEY),
    );
  return sketch(
    shapes,
    [-34, -19.5, 30, 12],
    [
      ["1", "left", [-12, 0]],
      ["2", "right", [12, 0]],
    ],
  );
};

const SAFETY_CONTROLLER = { w: 34, h: 60, terminals: [-9, -3, 3, 9] };

/**
 * safety draws a safety controller: a steel housing with its input terminals on top
 * and its outputs below, and a safety yellow face with the mark of a safety system,
 * ISA 5.1's diamond in a square. Its lamps light while it is healthy.
 */
const safety = (): Sketch.Sketch => {
  const { w, h, terminals } = SAFETY_CONTROLLER;
  const [x0, y0] = [-w / 2, -h / 2];
  const strips = [y0 + 0.6, y0 + h - 6.6];
  const at = [0, 1, 2, 3].map((i): Point => [-7.5, -12 + i * 5.5]);
  const shapes =
    F(Sketch.plate(x0, y0, w, h, 3)) +
    Sketch.fill(strips.map((y) => box(x0 + 2.5, y, w - 5, 6, 1)).join(""), GROUND) +
    Sketch.stroke(
      strips.flatMap((y) => terminals.map((x) => dot(x, y + 3, 1.6))).join(""),
      Sketch.STEEL.lit,
      0.9,
    ) +
    Sketch.fill(box(-14, -19, 28, 38, 2), SAFETY.yellow) +
    Sketch.stroke("M-12.6 -18.4H12.6", SAFETY.glint, 0.8) +
    Sketch.fill(box(-10.5, -15.5, 6, 22, 1.5), GROUND) +
    lamps(at, [{ at, when: OFF }]) +
    Sketch.stroke(
      `${box(0.5, -13, 10, 10, 0.5)}M5.5 -12L9.5 -8L5.5 -4L1.5 -8Z`,
      SAFETY.print,
      1.1,
    );
  const [a, b, c, d] = terminals;
  return sketch(
    shapes,
    [x0, y0, -x0, -y0],
    [
      ["1", "top", [a, y0]],
      ["2", "top", [b, y0]],
      ["3", "bottom", [c, -y0]],
      ["4", "bottom", [d, -y0]],
    ],
  );
};

/** GAP is how far a guard's door stands from its switch while open. */
const GAP = 14;

/**
 * guard draws a guard switch from the side: the switch with its head on the frame,
 * and the tongue on the edge of the door. Closed, the tongue sits in the head's slot
 * and the lamp is green. Open, the door and the tongue stand away and the lamp is
 * amber.
 */
const guard = (): Sketch.Sketch => {
  const door = (x: number): string =>
    F(Sketch.plate(x, -34, 4, 60, 1), Sketch.plate(x - 3, -24.5, 3, 9, 0.5)) +
    Sketch.fill(box(x - 12, -21.2, 10, 2.4, 0.8), MODULE.lit);
  const at: Point[] = [[-9, -7]];
  const shapes =
    F(Sketch.plate(-16, -14, 14, 34, 2), Sketch.plate(-17, -26, 17, 12, 2)) +
    Sketch.fill(box(-9, -22.2, 9.6, 4.4, 0.8), GROUND) +
    lamps(at, [
      { at, when: OFF },
      { at, lamp: "amber" },
    ]) +
    show(OFF, door(4)) +
    show(ON, door(4 + GAP));
  return sketch(
    shapes,
    [-17, -34, 8 + GAP, 26],
    [
      ["1", "left", [-16, 3]],
      ["2", "left", [-16, 11]],
    ],
  );
};

// ---- Specs

/**
 * Behavior names the state a device shows: a state of the switch enumeration that it
 * reports, a state of the light enumeration, or a state for each tier of a stack
 * light.
 */
export type Behavior = "report" | "light" | "tiers";

/** Kind draws a device and names the parts that show only while it is on or off. */
interface Kind {
  draw: () => Sketch.Sketch;
  behavior: Behavior;
  /** on and off name the parts that show only while the device is on, or off. */
  on?: string;
  off?: string;
}

const KINDS = {
  chassis: { draw: chassis, behavior: "report", on: "Lamps" },
  module: { draw: module, behavior: "report", on: "Lamps" },
  plc: { draw: plc, behavior: "report", on: "Lamps" },
  remote: { draw: remote, behavior: "report", on: "Lamps" },
  network: { draw: network, behavior: "report", on: "Lamps" },
  computer: { draw: computer, behavior: "report", on: "Lamps" },
  estop: { draw: estop, behavior: "report", on: "Pressed", off: "Released" },
  interlock: { draw: interlock, behavior: "report", off: "Permits" },
  stack: { draw: stack, behavior: "tiers" },
  light: { draw: light, behavior: "light" },
  beacon: { draw: beacon, behavior: "light", on: "Lit" },
  horn: { draw: horn, behavior: "report", on: "Sound" },
  arm: { draw: arm, behavior: "report", on: "Armed", off: "Safe" },
  safety: { draw: safety, behavior: "report", off: "Healthy" },
  guard: { draw: guard, behavior: "report", on: "Open", off: "Closed" },
} as const satisfies Record<string, Kind>;

/** KindName names a kind of control device. */
export type KindName = keyof typeof KINDS;

const ACTIVE = "active";
const ENTRY: schematic.symbol.Paint = { type: "entry", state: ACTIVE };

const whenAt = (state: string, value: number): schematic.symbol.Condition => ({
  type: "equals",
  state,
  values: [value],
});

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of a device whose drawing is shapes. What shows
 * only while on hides while its state is off, and the other way round. A light's glass
 * takes the color of its state, and each tier of a stack light lights by its own state.
 */
const looksOf = (
  shapes: string,
  { on = "On", off = "Off" }: Pick<Kind, "on" | "off">,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(GLASS)) {
    parts.push(part("glass", "Glass", GLASS));
    looks.push({ key: "glass", part: "glass", fill: ENTRY });
  }
  if (has(GLOW)) {
    parts.push(part("glow", "Glow", GLOW));
    looks.push({ key: "glow", part: "glow", fill: ENTRY });
  }
  if (has(ON)) {
    parts.push(part("on", on, ON));
    looks.push({ key: "on", part: "on", when: whenAt(ACTIVE, 0), hidden: true });
  }
  if (has(OFF)) {
    parts.push(part("off", off, OFF));
    looks.push({ key: "off", part: "off", when: whenAt(ACTIVE, 1), hidden: true });
  }
  for (const { key, name } of TIERS)
    if (has(tierClass(key))) {
      parts.push(part(key, name, tierClass(key)));
      looks.push({ key, part: key, when: whenAt(key, 0), hidden: true });
    }
  return { parts, looks };
};

const TIER_STATES: schematic.symbol.State[] = TIERS.map(({ key, name }) =>
  Custom.createFamilyState("light", key, name),
);

/** BEHAVIORS give each behavior its states, commands, and clicks. */
const BEHAVIORS: Record<Behavior, Pick<Sketch.BuiltinParams, "family" | "states">> = {
  report: { family: "contact" },
  light: { family: "light" },
  tiers: { states: TIER_STATES },
};

/** draw returns the spec of a control device of kind, which keeps one size. */
export const draw = (kind: KindName): schematic.symbol.Spec => {
  const k: Kind = KINDS[kind];
  const drawn = k.draw();
  return Sketch.createBuiltin(Sketch.layout(drawn), {
    ...BEHAVIORS[k.behavior],
    ...looksOf(drawn.shapes, k),
  });
};
