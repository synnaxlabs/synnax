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

import { Sketch } from "@/schematic/node/common/sketch";

type Point = [x: number, y: number];

/** WIRE is the width of a line with no tube. A conductor in a device draws at it, so a
 * wire meets the device with no step. */
const WIRE = 2;
/** TINT is how strongly a converter's window and a winding tint in their medium. */
const TINT = 0.22;
/** CHARGE is how strongly a battery's charge fills it, as a liquid tints a vessel. */
const CHARGE = 0.3;

const GROUND = "var(--pluto-gray-l0)";
const COLOR = "var(--pluto-symbol-display)";
/** KEY is the brightest ink of the theme, which an energized coil fills in. */
const KEY = "var(--pluto-gray-l11)";
/** REST is the ink of a mark that reads but is not lit. */
const REST = "var(--pluto-gray-l9)";
/** QUIET is the ink of a mark in a window while its device is off. */
const QUIET = "var(--pluto-gray-l7)";
/** DEAD is the gray of a conductor with no power on it. */
const DEAD = "var(--pluto-gray-l6)";
/** EDGE is the edge of a window cut into the steel. */
const EDGE = "var(--pluto-gray-l4)";
/** WHITE is the shine along a bus bar, white in both themes, as light is. */
const WHITE = "var(--pluto-white)";
const SANS = "var(--pluto-font-family)";
const MONO = "var(--pluto-code-font-family)";

/** CONDUCTOR marks the strokes in the node's color: a conductor, a winding, and a mark
 * that always carries power. */
const CONDUCTOR = "pluto-power__conductor";
/** SOLID marks the fills in the node's color: a conductor, a charge, and a winding's
 * medium. */
const SOLID = "pluto--solid";
/** LIT marks the strokes that are quiet while their device is off, and take the color
 * of its state while on: the marks in a window, and a conductor that only carries
 * power while the device is on. */
const LIT = "pluto-power__lit";
/** GLOW marks the fills that light as LIT strokes do: a window's tint, a word, and an
 * arrowhead. */
const GLOW = "pluto-power__glow";
/** ON marks what shows only while a device is on, such as a closed blade. */
const ON = "pluto-power__on";
/** OFF marks what shows only while a device is off, such as an open blade. */
const OFF = "pluto-power__off";
/** FAN marks a fan's blades and hub, which are lit while its device is on. */
const FAN = "pluto-power__fan";
/** CHARGED marks the fill of a battery, which follows its state of charge. */
const CHARGED = "pluto-power__charge";
/** FRONT marks the line along the front of a battery's charge, which moves with it. */
const FRONT = "pluto-power__front";

const n = (v: number): number => Math.round(v * 100) / 100;
const xy = ([x, y]: Point): string => `${n(x)} ${n(y)}`;

/** polyline is a path through pts. */
const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

/** dot is a circle of radius r at (x, y). */
const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** path draws d filled in c and edged in e, w wide, with its ends round when round is
 * set. */
const path = (
  d: string,
  c: string,
  e: string,
  w: number,
  { className, round = false }: { className?: string; round?: boolean } = {},
): string =>
  `<path${className == null ? "" : ` class="${className}"`} d="${d}" fill="${c}" ` +
  `stroke="${e}" stroke-width="${n(w)}"${round ? ' stroke-linecap="round"' : ""} ` +
  `stroke-linejoin="round" />`;

/** ink strokes d, w wide, in the node's color. */
const ink = (d: string, w: number, options: Sketch.StrokeOptions = {}): string =>
  Sketch.stroke(d, COLOR, w, {
    ...options,
    className: [CONDUCTOR, options.className].filter(Boolean).join(" "),
  });

/** conductor strokes d in the node's color at the width of a wire, square at its
 * ends, so it meets the wire. */
const conductor = (d: string): string => ink(d, WIRE, { cap: "butt" });

/** lit strokes d, w wide, in c until its device is on, when it takes the color of its
 * state. */
const lit = (
  d: string,
  w: number,
  { c = QUIET, cap = "round" }: { c?: string; cap?: "round" | "butt" } = {},
): string => Sketch.stroke(d, c, w, { cap, className: LIT });

/** show wraps body in a group of the class, which shows only in one state. */
const show = (className: string, body: string): string =>
  Sketch.group(` class="${className}"`, body);

const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/** box is a steel case w by h centered on (x, y), with corners of radius r. */
const box = (x: number, y: number, w: number, h: number, r: number = 3): Sketch.Shape =>
  Sketch.plate(x - w / 2, y - h / 2, w, h, r);

/** pane is a dark window w by h centered on (x, y), cut into a case. */
const pane = (x: number, y: number, w: number, h: number, r: number = 2): string =>
  path(Sketch.rounded(x, y, w, h, r), GROUND, EDGE, 1);

interface WordOptions {
  size: number;
  weight: number;
  family: string;
}

/**
 * word sets s centered on (x, y) in a window, quiet while its device is off and lit
 * while on. The theme styles every text, so a word sets its type and its quiet ink in
 * its own style. A look cannot fill a text over that style, so the span in it lights.
 */
const word = (
  x: number,
  y: number,
  s: string,
  { size, weight, family }: WordOptions,
): string =>
  `<text x="${n(x)}" y="${n(y)}" stroke="none" text-anchor="middle" ` +
  `dominant-baseline="middle" style="fill: ${QUIET}; font-size: ${size}px; ` +
  `font-weight: ${weight}; line-height: 1; font-family: ${family}">` +
  `<tspan class="${GLOW}">${s}</tspan></text>`;

// ---- IEC 60617 marks

/** Mark is a mark drawn in strokes: those that end round, and those that end square. */
interface Mark {
  round: string;
  square: string;
}

/** MarkAt draws a mark centered on (x, y), s times its size. */
type MarkAt = (x: number, y: number, s: number) => Mark;

/** pen is the width of a mark drawn s times its size: thinner when small, so it stays a
 * mark. */
const pen = (s: number): number => Math.min(1.4, 0.5 + 0.9 * s);

/** dc is the mark for direct current: a line over a dashed line. */
const dc: MarkAt = (x, y, s) => ({
  round: `M${n(x - 5 * s)} ${n(y - 1.7 * s)}H${n(x + 5 * s)}`,
  square: [-5, -1, 3]
    .map((d) => `M${n(x + d * s)} ${n(y + 1.7 * s)}h${n(2 * s)}`)
    .join(""),
});

/** waves returns the mark for alternating current: a sine wave, cycles wide. */
const waves =
  (cycles: number): MarkAt =>
  (x, y, s) => ({
    round: polyline(
      Array.from({ length: 33 }, (_, i): Point => {
        const t = i / 32;
        return [
          x + (t - 0.5) * 10 * s,
          y - 2.4 * s * Math.sin(t * cycles * 2 * Math.PI),
        ];
      }),
    ),
    square: "",
  });

const ac = waves(1);

/** strokeMarks strokes the marks, each s times its size, in c. Lit marks are quiet
 * until their device is on. */
const strokeMarks = (marks: Mark[], s: number, c: string, isLit: boolean): string => {
  const round = marks.map((m) => m.round).join("");
  const square = marks.map((m) => m.square).join("");
  const draw = (d: string, cap: "round" | "butt"): string =>
    d === ""
      ? ""
      : isLit
        ? lit(d, pen(s), { c, cap })
        : Sketch.stroke(d, c, pen(s), { cap });
  return draw(round, "round") + draw(square, "butt");
};

/**
 * split is the converter: a window cut on its diagonal from the bottom left corner to
 * the top right, with the input's mark above the cut and the output's below it. While
 * on, the marks light and the window tints in the medium.
 */
const split = (
  [x, y, w, h]: [number, number, number, number],
  [input, output]: [MarkAt, MarkAt],
  s: number = 1,
): string => {
  const [x0, x1, y0, y1] = [x - w / 2, x + w / 2, y - h / 2, y + h / 2];
  return (
    pane(x, y, w, h) +
    Sketch.fill(
      Sketch.rounded(x, y, w, h, 2),
      "none",
      GLOW,
      ` fill-opacity="${TINT}"`,
    ) +
    Sketch.stroke(`M${n(x0 + 1)} ${n(y1 - 1)}L${n(x1 - 1)} ${n(y0 + 1)}`, REST, 1) +
    strokeMarks(
      [input(x - w * 0.22, y - h * 0.22, s), output(x + w * 0.22, y + h * 0.22, s)],
      s,
      QUIET,
      true,
    )
  );
};

/** fan draws a fan seen from the front, r in radius at (x, y): curved blades on a hub
 * in a round opening. Its blades are lit while its device is on. */
const fan = (x: number, y: number, r: number): string => {
  const [r0, r1] = [r * 0.28, r * 0.82];
  const rm = (r0 + r1) * 0.55;
  const at = (radius: number, a: number): Point => [
    x + radius * Math.cos(a),
    y + radius * Math.sin(a),
  ];
  const blades = Array.from({ length: 5 }, (_, k) => {
    const a = (k * 2 * Math.PI) / 5;
    return `M${xy(at(r0, a))}Q${xy(at(rm, a + 0.55))} ${xy(at(r1, a + 0.9))}`;
  }).join("");
  return (
    path(dot(x, y, r), GROUND, EDGE, 1) +
    path(`${blades}${dot(x, y, r * 0.24)}`, GROUND, REST, 1.3, {
      className: FAN,
      round: true,
    })
  );
};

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

/** across places handles 1 and 2 at the ends of a device's conductors along its axis,
 * at y. */
const across = (reach: number, y: number = 0): Sketch.Handle[] => [
  ["1", "left", [-reach, y]],
  ["2", "right", [reach, y]],
];

// ---- Battery and test electronics

const BATTERY = { w: 46, h: 24, cells: 4 };

/**
 * battery draws a battery: a body in its medium with a seam between its cells, filled
 * from the left to its state of charge, with the positive terminal on the right. The
 * negative end meets its wire on the left, and the sense harness leaves under the
 * positive terminal.
 */
const battery = (): Sketch.Sketch => {
  const { w, h, cells } = BATTERY;
  const d = Sketch.rounded(0, 0, w, h, 4);
  const seams = Array.from(
    { length: cells - 1 },
    (_, i) => `M${n(-w / 2 + ((i + 1) * w) / cells)} ${-h / 2}V${h / 2}`,
  ).join("");
  const shapes =
    Sketch.fill(d, GROUND) +
    Sketch.fill(d, COLOR, `${SOLID} ${CHARGED}`, ` fill-opacity="${CHARGE}"`) +
    ink(`M${-w / 2} ${-h / 2}V${h / 2}`, 1.2, { cap: "butt", className: FRONT }) +
    ink(seams, 1, { cap: "butt", extra: ' opacity="0.5"' }) +
    ink(d, 1.5) +
    Sketch.fill(Sketch.rounded(w / 2 + 2.5, 0, 5, 10, 1.2), COLOR, SOLID);
  return sketch(
    shapes,
    [-w / 2 - 0.75, -h / 2 - 0.75, w / 2 + 5, h / 2 + 0.75],
    [
      ["1", "right", [w / 2 + 5, 0]],
      ["2", "left", [-w / 2, 0]],
      ["3", "right", [w / 2, 8]],
    ],
  );
};

/** LEVELS are the voltages of a BMS's cell groups on an axis zoomed to their spread,
 * from 0 to 1, in series order. */
const LEVELS = [0.7, 0.86, 0.76, 0.82, 0.66, 0.9, 0.78, 0.62, 0.84, 0.74];

/** bms draws a battery management system: a controller whose window shows the voltage
 * of each cell group it watches as a bar. Sense wires enter on the left and data leaves
 * on the right. */
const bms = (): Sketch.Sketch => {
  const [w, h, pw, ph] = [48, 30, 36, 18];
  const step = (pw - 10) / (LEVELS.length - 1);
  const base = ph / 2 - 4;
  const bars = LEVELS.map(
    (v, i) => `M${n(-pw / 2 + 5 + i * step)} ${base}V${n(base - v * (ph - 7))}`,
  ).join("");
  const shapes =
    F(box(0, 0, w, h)) +
    pane(0, 0, pw, ph) +
    Sketch.stroke(`M${-pw / 2 + 3} ${base + 2}H${pw / 2 - 3}`, QUIET, 1) +
    lit(bars, 1.8);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2));
};

/** STEPS are the steps of a cycler's schedule in its window: rest, charge at constant
 * current, hold at constant voltage, pause, and discharge. */
const STEPS: Record<string, Point[]> = {
  rest: [
    [-22, 0],
    [-17, 0],
  ],
  charge: [
    [-17, 0],
    [-17, -6.5],
    [-6, -6.5],
  ],
  hold: [
    [-6, -6.5],
    [-4, -4.4],
    [-1.5, -3],
    [1, -2.2],
    [3, -1.8],
  ],
  pause: [
    [3, -1.8],
    [3, 0],
    [8, 0],
  ],
  discharge: [
    [8, 0],
    [8, 6.5],
    [19, 6.5],
    [19, 0],
    [22, 0],
  ],
};

/** NOW is the step that a cycler runs while it is on. */
const NOW = "hold";

/** POLES is how far a cycler's positive and negative terminals sit from its axis. */
const POLES = 6;

/**
 * cycler draws one channel of a battery cycler: an instrument whose window shows its
 * schedule, with the step it runs lit while it is on. AC enters on the left, and the
 * positive and negative of its DC side leave on the right.
 */
const cycler = (): Sketch.Sketch => {
  const [w, h] = [60, 32];
  const others = Object.entries(STEPS)
    .filter(([k]) => k !== NOW)
    .map(([, pts]) => polyline(pts))
    .join("");
  const shapes =
    F(box(0, 0, w, h)) +
    pane(0, 0, 50, 22) +
    Sketch.stroke("M-23 0H23", QUIET, 0.8, {
      cap: "butt",
      extra: ' stroke-dasharray="1 2"',
    }) +
    Sketch.stroke(others, REST, 1.1) +
    lit(polyline(STEPS[NOW]), 1.8) +
    conductor(`M${-w / 2} 0H-25M25 ${-POLES}H${w / 2}M25 ${POLES}H${w / 2}`);
  return sketch(
    shapes,
    [-w / 2, -h / 2, w / 2, h / 2],
    [
      ["1", "left", [-w / 2, 0]],
      ["2", "right", [w / 2, -POLES]],
      ["3", "right", [w / 2, POLES]],
    ],
  );
};

/** knobs draws the round controls of an instrument's panel at x, one above the axis
 * and one below, each with its pointer turned to its angle in degrees. */
const knobs = (x: number, at: Array<[y: number, deg: number]>): string => {
  const r = 3.6;
  const pointers = at
    .map(([y, deg]) => {
      const a = (deg * Math.PI) / 180;
      const along = (d: number): Point => [x + Math.cos(a) * d, y + Math.sin(a) * d];
      return `M${xy(along(0.8))}L${xy(along(r - 1))}`;
    })
    .join("");
  return (
    path(
      at.map(([y]) => dot(x, y, r)).join(""),
      Sketch.STEEL.lit,
      Sketch.STEEL.edge,
      1,
    ) + Sketch.stroke(pointers, GROUND, 1.1)
  );
};

/** supply draws a DC power supply: an instrument with the DC mark on its display and
 * two knobs. AC enters on the left and DC leaves on the right. */
const supply = (): Sketch.Sketch => {
  const [w, h] = [52, 28];
  const shapes =
    F(box(0, 0, w, h)) +
    pane(-7, 0, 30, 18) +
    strokeMarks([dc(-7, 0, 1.25)], 1.25, QUIET, true) +
    knobs(15, [
      [-5.5, -50],
      [5.5, -130],
    ]) +
    conductor(`M${-w / 2} 0H-22M21 0H${w / 2}`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2));
};

/** eload draws an electronic load: an instrument with the variable resistor on its
 * display, and a fan for the heat it sinks. Power enters on the left. */
const eload = (): Sketch.Sketch => {
  const [w, h] = [56, 30];
  const shapes =
    F(box(0, 0, w, h)) +
    pane(-10, 0, 28, 20) +
    lit(`${Sketch.rounded(-10, 0, 14, 5.5, 0.8)}M-18.5 6.5L-2.8 -5.2`, 1.3) +
    Sketch.fill("M-1.2 -6.4l-1.2 4.6l-3 -3.4Z", QUIET, GLOW) +
    fan(15, 0, 10) +
    conductor(`M${-w / 2} 0H-24`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], [["1", "left", [-w / 2, 0]]]);
};

/** inverter draws an inverter: a square wall box with the converter of DC to AC. */
const inverter = (): Sketch.Sketch => {
  const [w, h] = [40, 40];
  const shapes =
    F(box(0, 0, w, h)) +
    split([0, 0, 28, 28], [dc, ac]) +
    conductor(`M${-w / 2} 0H-14M14 0H${w / 2}`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2));
};

/** dcdc draws a DC-DC converter: a low brick with the converter of DC to DC. */
const dcdc = (): Sketch.Sketch => {
  const [w, h] = [44, 28];
  const shapes =
    F(box(0, 0, w, h)) +
    split([0, 0, 34, 18], [dc, dc]) +
    conductor(`M${-w / 2} 0H-17M17 0H${w / 2}`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2));
};

/** BANK_STEPS is how many resistor steps a load bank draws. */
const BANK_STEPS = 3;

/**
 * bank draws a resistor or a load bank: a resistor for each step between two rails,
 * and the fan that carries the heat away. Power enters on the left. The steps and the
 * rails carry power while the bank is on.
 */
const bank = (): Sketch.Sketch => {
  const [w, h, x0, x1] = [60, 38, -23, 1];
  const gap = 20 / (BANK_STEPS - 1);
  const zig = (y: number): string =>
    `${polyline(
      Array.from({ length: 13 }, (_, i): Point => {
        const x = x0 + 3 + ((x1 - x0 - 6) * i) / 12;
        return [x, i === 0 || i === 12 ? y : y + (i % 2 === 1 ? -2 : 2)];
      }),
    )}M${x0} ${n(y)}h3M${x1 - 3} ${n(y)}h3`;
  const steps = Array.from({ length: BANK_STEPS }, (_, i) => zig(-10 + i * gap)).join(
    "",
  );
  const shapes =
    F(box(0, 0, w, h)) +
    pane(-11, 0, 30, 30) +
    lit(steps, 1.3, { c: DEAD }) +
    lit(`M${x0} -11.5V11.5M${x1} -11.5V11.5`, WIRE, { c: DEAD, cap: "butt" }) +
    fan(17, 0, 10) +
    conductor(`M${-w / 2} 0H${x0 - 1}`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], [["1", "left", [-w / 2, 0]]]);
};

// ---- Switching and protection

/**
 * SWITCH is the case of a switch: its size, its window, where its blade hinges and
 * meets its fixed contact, and how far the blade swings open, in degrees. The blade is
 * as wide as a wire, so a closed contact reads as one wire.
 */
const SWITCH = { w: 40, h: 28, pane: [32, 20], hinge: -10, jaw: 10, open: 32 } as const;

/** Qualifier is the mark on a fixed contact that says what the switch can break, and
 * the width it draws at. */
interface Qualifier {
  d: (x: number) => string;
  w: number;
}

/** QUALIFIERS are the IEC 60617 marks on a fixed contact. */
const QUALIFIERS = {
  // A circuit breaker breaks fault current: an x.
  breaker: { d: (x) => `M${x - 3.2} -3.2l6.4 6.4M${x - 3.2} 3.2l6.4 -6.4`, w: 1.5 },
  // A disconnector breaks no load: a bar across.
  disconnector: { d: (x) => `M${x} -4.4V4.4`, w: 1.8 },
  // A contactor switches a load many times: a half circle.
  contactor: { d: (x) => `M${x + 3.4} -3.4A3.4 3.4 0 0 0 ${x + 3.4} 3.4`, w: 1.5 },
} as const satisfies Record<string, Qualifier>;

/**
 * contact draws a switch in its case: the line side, the blade on its hinge, and the
 * fixed contact with its qualifier. Closed, the blade lies on the axis, the load side
 * carries power, and the qualifier is lit. Open, the blade swings up and the load side
 * is dead. Each side's conductor reaches reach from the center.
 */
const contact = (qualifier: keyof typeof QUALIFIERS, reach: number): string => {
  const { w, h, hinge, jaw, open } = SWITCH;
  const [pw, ph] = SWITCH.pane;
  const a = (-open * Math.PI) / 180;
  const tip: Point = [hinge + (jaw - hinge) * Math.cos(a), (jaw - hinge) * Math.sin(a)];
  const q: Qualifier = QUALIFIERS[qualifier];
  return (
    F(box(0, 0, w, h)) +
    pane(0, 0, pw, ph) +
    conductor(`M${-reach} 0H${hinge}`) +
    show(ON, conductor(`M${hinge} 0H${reach}`)) +
    show(
      OFF,
      ink(`M${hinge} 0L${xy(tip)}`, WIRE) +
        Sketch.stroke(`M${jaw} 0H${reach}`, DEAD, WIRE, { cap: "butt" }),
    ) +
    lit(q.d(jaw), q.w, { c: REST })
  );
};

/** TOP is the top of a switch's case. */
const TOP = -SWITCH.h / 2;

/** COIL is a contactor coil's width, height, and the stem it sits on. */
const COIL = { w: 18, h: 10, stem: 8 };

/**
 * contactor draws a contactor: the contact, and its coil on a stem above. The coil
 * fills while the contactor is on, as a valve's actuator fills, and the blade shows
 * the contact. The coil's control wire meets the top of the coil.
 */
const contactor = (): Sketch.Sketch => {
  const reach = SWITCH.w / 2;
  const cy = TOP - COIL.stem - COIL.h / 2;
  const coil = Sketch.rounded(0, cy, COIL.w, COIL.h, 1.5);
  const shapes =
    contact("contactor", reach) +
    Sketch.stroke(`M0 ${TOP}V${TOP - COIL.stem}`, REST, 1.2, {
      cap: "butt",
      extra: ' stroke-dasharray="2 1.6"',
    }) +
    path(coil, GROUND, REST, 1.4) +
    show(
      ON,
      `<path d="${coil}" fill="${KEY}" fill-opacity="0.85" stroke="${KEY}" ` +
        `stroke-width="1.4" stroke-linejoin="round" />`,
    );
  const top = cy - COIL.h / 2;
  return sketch(
    shapes,
    [-reach, top - 0.7, reach, SWITCH.h / 2],
    [...across(reach), ["3", "top", [0, top]]],
  );
};

/** DRAWOUT is how far a drawout breaker's plug-in contacts reach past its case. */
const DRAWOUT = 11;

/**
 * breaker draws a circuit breaker. A drawout breaker has plug-in contacts at each end,
 * the chevrons of the one-line standards. The line side's chevrons always carry power,
 * and the load side's are lit while the breaker is closed.
 */
const breaker = (drawout: boolean): Sketch.Sketch => {
  const reach = SWITCH.w / 2 + (drawout ? DRAWOUT : 0);
  const x = SWITCH.w / 2 + DRAWOUT - 2.5;
  const chevrons = (s: number): string =>
    `M${s * (x - 3)} -5L${s * x} 0L${s * (x - 3)} 5` +
    `M${s * (x - 6)} -5L${s * (x - 3)} 0L${s * (x - 6)} 5`;
  const shapes =
    contact("breaker", reach) +
    (drawout ? ink(chevrons(-1), 1.4) + lit(chevrons(1), 1.4) : "");
  return sketch(shapes, [-reach, TOP, reach, -TOP], across(reach));
};

/** disconnect draws a disconnect switch, worked by hand: the contact and its handle on
 * a stem. */
const disconnect = (): Sketch.Sketch => {
  const reach = SWITCH.w / 2;
  const shapes =
    contact("disconnector", reach) +
    Sketch.stroke(`M0 ${TOP}V${TOP - 10}M-7 ${TOP - 10}H7`, REST, 1.6);
  return sketch(shapes, [-reach, TOP - 10.8, reach, -TOP], across(reach));
};

const FUSE = { l: 21, r: 6.5, cap: 5.5 };

/**
 * fuse draws a cartridge fuse: two steel ferrules and a dark body, the IEC rectangle,
 * with the element through it. A blown fuse's element parts at its neck, and the part
 * on the load side is dead.
 */
const fuse = (): Sketch.Sketch => {
  const { l, r, cap } = FUSE;
  const e = l - cap;
  const t = WIRE / 2;
  const neck = 0.4 * t;
  const half = (s: number): string =>
    `${polyline([
      [s * e, -t],
      [s * 3, -t],
      [s * 1.4, -neck],
      [0, -neck],
      [0, neck],
      [s * 1.4, neck],
      [s * 3, t],
      [s * e, t],
    ])}Z`;
  // parted is the part of a blown element on one side of the neck: from the ferrule
  // to the break at x, where it ends in jagged points.
  const parted = (s: number, x: number, jag: Point[]): string =>
    `${polyline([[s * e, -t], [s * x, -t], ...jag, [s * x, t], [s * e, t]])}Z`;
  const shapes =
    path(Sketch.rounded(0, 0, 2 * e + 2, 2 * r, 2.5), GROUND, QUIET, 1) +
    Sketch.fill(half(-1) + half(1), COLOR, `${SOLID} ${OFF}`) +
    Sketch.fill(
      parted(-1, 3.6, [
        [-2.6, -0.55 * t],
        [-2.9, 0.2 * t],
        [-2.4, 0.65 * t],
      ]),
      COLOR,
      `${SOLID} ${ON}`,
    ) +
    Sketch.fill(
      parted(1, 3.8, [
        [2.8, -0.4 * t],
        [3.2, 0.35 * t],
        [2.7, 0.75 * t],
      ]),
      DEAD,
      ON,
    ) +
    F(
      Sketch.plate(-l, -r - 1, cap, 2 * r + 2, 1.5),
      Sketch.plate(l - cap, -r - 1, cap, 2 * r + 2, 1.5),
    );
  return sketch(shapes, [-l, -r - 1, l, r + 1], across(l));
};

// ---- Sources and distribution

/**
 * transformer draws the IEC two winding transformer: two overlapping circles, each
 * tinted in the medium of its winding, with the winding's connection inside it: delta
 * on the line side, wye on the load side.
 */
const transformer = (): Sketch.Sketch => {
  const [r, d] = [14, 9.5];
  const disc = (x: number): string =>
    `M${n(x - r)} 0A${r} ${r} 0 1 1 ${n(x + r)} 0A${r} ${r} 0 1 1 ${n(x - r)} 0Z`;
  const delta = (x: number): string => `M${n(x)} -4.2L${n(x + 3.9)} 2.6H${n(x - 3.9)}Z`;
  const wye = (x: number): string =>
    `M${n(x)} 0V-4.4M${n(x)} 0L${n(x + 3.8)} 2.6M${n(x)} 0L${n(x - 3.8)} 2.6`;
  const tint = ` fill-opacity="${TINT}"`;
  const shapes =
    Sketch.fill(disc(-d) + disc(d), GROUND) +
    Sketch.fill(disc(-d), COLOR, SOLID, tint) +
    Sketch.fill(disc(d), COLOR, SOLID, tint) +
    ink(disc(-d) + disc(d), 2) +
    ink(delta(-d - 5) + wye(d + 5), 1.3);
  const reach = d + r;
  return sketch(shapes, [-reach - 1, -r - 1, reach + 1, r + 1], across(reach));
};

/** BUS is a bus bar's length, its height, where its incomer meets its top, and where
 * each feeder leaves its bottom. */
const BUS = { len: 270, h: 7, feed: -70, taps: [-105, -35, 35, 105] };

/** bus draws a bus bar: a thick conductor that an incomer feeds from above and
 * feeders leave below. */
const bus = (): Sketch.Sketch => {
  const { len, h, feed, taps } = BUS;
  const shapes =
    Sketch.fill(Sketch.rounded(0, 0, len, h, 2), COLOR, SOLID) +
    Sketch.stroke(`M${-len / 2 + 2} ${-h / 2 + 1.2}H${len / 2 - 2}`, WHITE, 1, {
      extra: ' stroke-opacity="0.3"',
    });
  return sketch(
    shapes,
    [-len / 2, -h / 2, len / 2, h / 2],
    [
      ["1", "top", [feed, -h / 2]],
      ...taps.map((x, i): Sketch.Handle => [String(i + 2), "bottom", [x, h / 2]]),
    ],
  );
};

/** ground draws the IEC earth: three bars that shorten toward the earth, under the end
 * of the wire that comes down to it. */
const ground = (): Sketch.Sketch =>
  sketch(
    Sketch.stroke("M-11 0H11M-7 5H7M-3 10H3", REST, 2.2),
    [-12.1, -1.1, 12.1, 11.1],
    [["1", "top", [0, 0]]],
  );

/** UTILITY is where the line leaves a utility tower's insulator. */
const UTILITY: Point = [17, 4];

/**
 * utility draws the point where the site takes power from the grid: a lattice tower
 * in steel, its line hanging from an insulator at the end of its arm.
 */
const utility = (): Sketch.Sketch => {
  const base = 36;
  const at = (y: number): number => 13 - (9 * (base - y)) / (base + 8);
  const brace = (ya: number, yb: number): Sketch.Shape[] => [
    Sketch.member(-at(ya), ya, at(yb), yb, 1.3),
    Sketch.member(at(ya), ya, -at(yb), yb, 1.3),
  ];
  const insulator = [0, 1, 2].map((k) => Sketch.rounded(17, -5 + k * 2.6, 6, 1.6, 0.8));
  const shapes =
    Sketch.paint(
      { fill: Sketch.STEEL.fill, edge: Sketch.STEEL.edge },
      ...brace(base, 14),
      ...brace(14, -8),
    ) +
    F(Sketch.member(-13, base, -4, -8, 2.4), Sketch.member(13, base, 4, -8, 2.4)) +
    F(Sketch.member(-4, -8, 0, -22, 2.2)) +
    F(Sketch.member(4, -8, 0, -22, 2.2)) +
    F(Sketch.plate(-19, -9.5, 38, 2.8, 1), Sketch.plate(-17, base, 34, 2.6, 1)) +
    Sketch.fill(`${Sketch.rounded(17, -6.15, 1, 1.1, 0)}${insulator.join("")}`, REST) +
    conductor(`M17 1V${UTILITY[1]}`);
  return sketch(shapes, [-19, -23.2, 20, base + 2.6], [["1", "bottom", UTILITY]]);
};

/** METER is the height of a power meter's head above the wire it measures, and the
 * head's radius. */
const METER = { cy: -27, r: 12.5, reach: 7.5 };

/**
 * meter draws a power meter: a current transformer around the wire, which passes on
 * through it, and the round meter on a neck, with its quantity on its face.
 */
const meter = (): Sketch.Sketch => {
  const { cy, r, reach } = METER;
  const shapes =
    conductor(`M${-reach} 0H${reach}`) +
    F(
      Sketch.plate(-4.5, -9.5, 9, 8, 1.5),
      Sketch.plate(-4.5, 1.5, 9, 8, 1.5),
      Sketch.plate(-2.5, -15.5, 5, 5.5, 0.5),
    ) +
    path(dot(0, cy, r), Sketch.STEEL.fill, Sketch.STEEL.edge, 1) +
    Sketch.stroke(
      `M-8.8 ${cy - 8.8}A${r} ${r} 0 0 1 8.8 ${cy - 8.8}`,
      Sketch.STEEL.lit,
      1,
    ) +
    Sketch.fill(dot(0, cy, 9.2), GROUND) +
    word(0, cy + 0.6, "kW", { size: 8.5, weight: 500, family: MONO });
  return sketch(shapes, [-r - 0.5, cy - r - 0.5, r + 0.5, 9.5], across(reach));
};

/**
 * ups draws an uninterruptible power supply: a cabinet whose window shows its power
 * path, as its own panel does. The rectifier feeds the DC link and the battery, the
 * inverter feeds the load, and the static bypass waits above them. The rectifier's
 * input carries power while the UPS is on, which is while it runs online.
 */
const ups = (): Sketch.Sketch => {
  const [w, h, y, by] = [64, 52, 8, -11];
  const conv = [-15, 15];
  const small = 0.36;
  const marks = [
    ac(-15 - 2.6, y - 2.6, small),
    dc(-15 + 2.6, y + 2.6, small),
    dc(15 - 2.6, y - 2.6, small),
    ac(15 + 2.6, y + 2.6, small),
  ];
  const shapes =
    F(box(0, 0, w, h)) +
    pane(0, 0, 56, 44) +
    conductor(`M${-w / 2} ${y}H-28M28 ${y}H${w / 2}`) +
    lit(`M-28 ${y}H-21`, WIRE, { c: DEAD, cap: "butt" }) +
    ink(`M-9 ${y}H9M21 ${y}H28`, WIRE, { cap: "butt" }) +
    ink(`M0 ${y}V${y + 7}M-6 ${y + 7}H6`, 1.5) +
    ink(`M-3 ${y + 10.5}H3`, 2.8, { cap: "butt" }) +
    ink(`M-24 ${y}V${by}H-6M6 ${by}H24V${y}M-6 ${by}l9 -4.5`, 1.2) +
    path(
      conv.map((x) => Sketch.rounded(x, y, 12, 12, 1.5)).join(""),
      GROUND,
      REST,
      1.2,
    ) +
    Sketch.stroke(
      conv.map((x) => `M${x - 5} ${y + 5}L${x + 5} ${y - 5}`).join(""),
      REST,
      0.9,
    ) +
    strokeMarks(marks, small, REST, false);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2, y));
};

/** DRIVE_SPEED is how full a drive's keypad shows its output frequency. */
const DRIVE_SPEED = 0.7;

/**
 * drive draws a variable frequency drive: a tall enclosure with its keypad on top,
 * which shows the output frequency as a bar, and the converter of fixed AC to variable
 * AC.
 */
const drive = (): Sketch.Sketch => {
  const [w, h, y] = [34, 50, 7];
  const shapes =
    F(box(0, 0, w, h)) +
    pane(0, -15, 24, 9, 1.5) +
    lit(`M-9 -15H${n(-9 + 18 * DRIVE_SPEED)}`, 2, { cap: "butt" }) +
    split([0, y, 24, 24], [waves(1.5), ac], 0.9) +
    conductor(`M${-w / 2} ${y}H-12M12 ${y}H${w / 2}`);
  return sketch(shapes, [-w / 2, -h / 2, w / 2, h / 2], across(w / 2, y));
};

/**
 * imd draws an insulation monitor: a DIN rail module with the resistance mark on its
 * face. It sits between a live system above and earth below.
 */
const imd = (): Sketch.Sketch => {
  const [w, h] = [26, 44];
  const screws = [-6, 6]
    .flatMap((x) => [-17.5, 17.5].map((y) => dot(x, y, 1.7)))
    .join("");
  const shapes =
    F(box(0, 0, w, h, 2.5)) +
    F(Sketch.plate(-w / 2 + 2, -11, w - 4, 22, 2)) +
    path(screws, GROUND, Sketch.STEEL.edge, 0.8) +
    pane(0, -3, 16, 11, 1.5) +
    word(0, -2.4, "Ω", { size: 9, weight: 600, family: SANS }) +
    lit("M-5 6.5H5", 1.6);
  return sketch(
    shapes,
    [-w / 2, -h / 2, w / 2, h / 2],
    [
      ["1", "top", [0, -h / 2]],
      ["2", "bottom", [0, h / 2]],
    ],
  );
};

// ---- Specs

/**
 * Behavior names what a device shows: a state of the switch enumeration that it
 * reports, the same state with the commands and click of a switch, the charge it
 * holds, or nothing.
 */
type Behavior = "report" | "switch" | "charge" | "still";

/** Kind draws a device and names the parts that show only while it is on or off. */
interface Kind {
  draw: () => Sketch.Sketch;
  behavior: Behavior;
  on?: string;
  off?: string;
}

const KINDS = {
  battery: { draw: battery, behavior: "charge" },
  bms: { draw: bms, behavior: "report" },
  cycler: { draw: cycler, behavior: "report" },
  supply: { draw: supply, behavior: "report" },
  eload: { draw: eload, behavior: "report" },
  inverter: { draw: inverter, behavior: "report" },
  dcdc: { draw: dcdc, behavior: "report" },
  bank: { draw: bank, behavior: "report" },
  contactor: { draw: contactor, behavior: "switch", on: "Closed", off: "Open" },
  breaker: {
    draw: () => breaker(false),
    behavior: "switch",
    on: "Closed",
    off: "Open",
  },
  drawout: { draw: () => breaker(true), behavior: "switch", on: "Closed", off: "Open" },
  disconnect: { draw: disconnect, behavior: "report", on: "Closed", off: "Open" },
  fuse: { draw: fuse, behavior: "report", on: "Blown", off: "Intact" },
  utility: { draw: utility, behavior: "still" },
  transformer: { draw: transformer, behavior: "still" },
  bus: { draw: bus, behavior: "still" },
  ground: { draw: ground, behavior: "still" },
  meter: { draw: meter, behavior: "report" },
  ups: { draw: ups, behavior: "report" },
  drive: { draw: drive, behavior: "report" },
  imd: { draw: imd, behavior: "report" },
} as const satisfies Record<string, Kind>;

/** KindName names a kind of power device. */
export type KindName = keyof typeof KINDS;

const ACTIVE = "active";
/** VALUE is the key of the number state that holds a battery's state of charge. */
const VALUE = "value";

const CHARGE_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

const NODE: schematic.symbol.Paint = { type: "node" };
const ENTRY: schematic.symbol.Paint = { type: "entry", state: ACTIVE };
/** BRIGHT is the brightest ink of the theme, which a running fan's blades draw in. The
 * theme shows white as its brightest mark: white on a dark theme, black on a light
 * one. */
const BRIGHT: schematic.symbol.Paint = {
  type: "color",
  value: { type: "fixed", value: color.construct("#ffffff") },
};

const when = (value: number): schematic.symbol.Condition => ({
  type: "equals",
  state: ACTIVE,
  values: [value],
});

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of a device whose drawing is shapes, width wide.
 * A conductor takes the node's color. While on, the marks in a window and the
 * conductors that only carry power then take the color of the state, and a fan is lit.
 * What shows only while on hides while off, and the other way round. A battery's
 * charge fills from the left to its value, and the line along its front moves with it.
 */
const looksOf = (
  shapes: string,
  width: number,
  { on = "On", off = "Off" }: Pick<Kind, "on" | "off">,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(CONDUCTOR)) {
    parts.push(part("conductor", "Conductor", CONDUCTOR));
    looks.push({ key: "conductor", part: "conductor", stroke: NODE });
  }
  if (has(SOLID)) {
    parts.push(part("solid", "Solid", SOLID));
    looks.push({ key: "solid", part: "solid", fill: NODE });
  }
  if (has(LIT)) {
    parts.push(part("lit", "Lit", LIT));
    looks.push({ key: "lit", part: "lit", when: when(1), stroke: ENTRY });
  }
  if (has(GLOW)) {
    parts.push(part("glow", "Glow", GLOW));
    looks.push({ key: "glow", part: "glow", when: when(1), fill: ENTRY });
  }
  if (has(FAN)) {
    parts.push(part("fan", "Fan", FAN));
    looks.push({ key: "fan", part: "fan", when: when(1), stroke: BRIGHT });
  }
  if (has(ON)) {
    parts.push(part("on", on, ON));
    looks.push({ key: "on", part: "on", when: when(0), hidden: true });
  }
  if (has(OFF)) {
    parts.push(part("off", off, OFF));
    looks.push({ key: "off", part: "off", when: when(1), hidden: true });
  }
  if (has(CHARGED)) {
    parts.push(part("charge", "Charge", CHARGED), part("front", "Front", FRONT));
    looks.push(
      {
        key: "charge",
        part: "charge",
        motion: { type: "level", state: VALUE, side: "left" },
      },
      {
        key: "front",
        part: "front",
        motion: {
          type: "move",
          state: VALUE,
          from: { x: 0, y: 0 },
          to: { x: n((BATTERY.w / width) * 1e4) / 1e4, y: 0 },
        },
      },
    );
  }
  return { parts, looks };
};

/** BEHAVIORS give each behavior its states, commands, and clicks. */
const BEHAVIORS: Record<
  Behavior,
  Pick<Sketch.BuiltinParams, "family" | "states" | "interactions">
> = {
  report: { family: "contact" },
  switch: { family: "switch" },
  charge: { states: CHARGE_STATES, interactions: [] },
  still: {},
};

/** draw returns the spec of a power device of kind, which keeps one size. */
export const draw = (kind: KindName): schematic.symbol.Spec => {
  const k: Kind = KINDS[kind];
  const laid = Sketch.layout(k.draw());
  return Sketch.createBuiltin(laid, {
    ...BEHAVIORS[k.behavior],
    ...looksOf(laid.svg, laid.width, k),
  });
};
