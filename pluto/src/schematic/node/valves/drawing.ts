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

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

/** L is the half length of a valve body, from its center to a line port. */
const L = 41.5;
/** REACH is a valve's half length over the outer width of its pipe. */
const REACH = 1.75;
/** SLOPE is the rise of an arm's edge per unit of length. */
const SLOPE = 0.506;
/** H is half the height of an arm's base. */
const H = L * SLOPE;
/** STEM is the height of an actuator's stem above the body's center. */
const STEM = 33;
/** COIL is the width and height of a solenoid's coil. */
const COIL = { width: 34, height: 19 };
/** DOME is the radius of a diaphragm actuator's dome. */
const DOME = 16;
/** MOTOR is the radius of a motor. */
const MOTOR = 14;
/** CYLINDER is the width and height of a piston actuator's barrel, caps included. */
const CYLINDER = { width: 24, height: 46 };
/** CAP is the height of each end cap of a piston actuator, and LIP how far each cap
 * reaches past the barrel. */
const CAP = 5;
const LIP = 3;
/** STROKE is how far a piston rides up its barrel from where it sits shut. */
const STROKE = 26;
/** POSITIONER is the box of a positioner beside a diaphragm actuator. */
const POSITIONER = { x: -50, y: -48, width: 26, height: 15 };
/** S scales the sizes of springs, sense lines, handles, and arrows, which are given for
 * a body of half length 17.5, to a body of half length L. */
const S = L / 17.5;
/** SENSE is how far past the body a regulator's sense line meets the pipe. */
const SENSE = 14 * S;
/** PIPE is half the outer width of the pipe a sense line drops onto, for a node at a
 * scale of 1. A valve sizes to its pipe, so it is one share of L at every width. */
const PIPE = L / (2 * REACH);

const { round: n } = Sketch;

interface Box {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

const union = (a: Box, b: Box): Box => ({
  x0: Math.min(a.x0, b.x0),
  x1: Math.max(a.x1, b.x1),
  y0: Math.min(a.y0, b.y0),
  y1: Math.max(a.y1, b.y1),
});

const ring = (r: number, cx = 0, cy = 0): string =>
  `M${n(cx - r)} ${n(cy)}A${n(r)} ${n(r)} 0 1 1 ${n(cx + r)} ${n(cy)}` +
  `A${n(r)} ${n(r)} 0 1 1 ${n(cx - r)} ${n(cy)}Z`;

const rounded = (cx: number, cy: number, w: number, h: number, r: number): string => {
  const [x0, x1, y0, y1] = [cx - w / 2, cx + w / 2, cy - h / 2, cy + h / 2];
  const a = `A${n(r)} ${n(r)} 0 0 1`;
  return (
    `M${n(x0 + r)} ${n(y0)}H${n(x1 - r)}${a} ${n(x1)} ${n(y0 + r)}V${n(y1 - r)}` +
    `${a} ${n(x1 - r)} ${n(y1)}H${n(x0 + r)}${a} ${n(x0)} ${n(y1 - r)}V${n(y0 + r)}` +
    `${a} ${n(x0 + r)} ${n(y0)}Z`
  );
};

/** arm is one triangle of the bowtie: its tip at the center, its base l along angle a,
 * in degrees. */
const arm = (l: number, a: number): string => {
  const [h, t, k] = [l * SLOPE, l * 0.118, 0.45];
  const len = Math.hypot(l, h);
  const [c, s] = [Math.cos((a * Math.PI) / 180), Math.sin((a * Math.PI) / 180)];
  const p = (x: number, y: number): string => `${n(x * c - y * s)} ${n(x * s + y * c)}`;
  const [ux, uy] = [-l / len, h / len];
  return (
    `M0 0L${p(l + ux * t, -h + uy * t)}` +
    `C${p(l + ux * t * k, -h + uy * t * k)} ${p(l, -h + t * k)} ${p(l, -h + t)}` +
    `L${p(l, h - t)}` +
    `C${p(l, h - t * k)} ${p(l + ux * t * k, h - uy * t * k)} ` +
    `${p(l + ux * t, h - uy * t)}Z`
  );
};

/** armBox is the box around an arm of half length l along angle a. */
const armBox = (l: number, a: number, h: number): Box => {
  switch (a) {
    case 0:
      return { x0: 0, x1: l, y0: -h, y1: h };
    case 90:
      return { x0: -h, x1: h, y0: 0, y1: l };
    case 180:
      return { x0: -l, x1: 0, y0: -h, y1: h };
    default:
      return { x0: -h, x1: h, y0: -l, y1: 0 };
  }
};

const BODY = "pluto-valve__body";
const ACTUATOR = "pluto-valve__actuator";
/** OPEN_CLASS and SHUT_CLASS mark the parts of an actuator that show only while its
 * valve is open, or only while it is shut, such as a piston at each end of its
 * stroke. */
const OPEN_CLASS = "pluto-valve__open";
const SHUT_CLASS = "pluto-valve__shut";

/** OPEN is how strong a valve's fill draws while it is open. */
const OPEN = 0.4;

/** OPEN_BODY is how strong an open body's fill draws over the medium's tint, so the two
 * together draw at OPEN. */
const OPEN_BODY = Sketch.round(1 - (1 - OPEN) / (1 - Flow.TINT.rest));

/** opened fills d at opacity while the valve is open. */
const opened = (d: string, opacity: number, seated: boolean): string =>
  `<path class="${BODY}" d="${d}" fill-opacity="${opacity}"${
    seated ? ' stroke-linejoin="round" />' : " />"
  }`;

/** Markup builds the shapes of a valve by their role. */
const body = (d: string, seated = false): string =>
  Sketch.tint(d) + opened(d, OPEN_BODY, seated);
const actuated = (d: string): string =>
  `<path class="${ACTUATOR}" d="${d}" fill-opacity="${OPEN}" />`;
const line = (d: string): string => `<path d="${d}" fill="none" />`;
const ink = (d: string, className?: string): string =>
  Sketch.fill(
    d,
    Sketch.COLOR,
    className == null ? Custom.SOLID : `${Custom.SOLID} ${className}`,
  );
const inset = (d: string): string => `<path d="${d}" fill="${Sketch.GROUND}" />`;
/** tint fills d while the actuator is driven, at opacity, with no stroke. */
const tint = (d: string, opacity: number): string =>
  `<path class="${ACTUATOR}" d="${d}" fill-opacity="${opacity}" stroke="none" />`;
/** track fills d faintly in the valve's color at all times, with no stroke. */
const track = (d: string): string =>
  `<path class="${Custom.SOLID}" d="${d}" fill="${Sketch.COLOR}" fill-opacity="0.18" ` +
  `stroke="none" />`;

/** Mark is what sits at a valve body's center and names its type. */
interface Mark {
  markup: string;
  box?: Box;
}

const SIDE: Record<number, location.Outer> = {
  0: "right",
  90: "bottom",
  180: "left",
  270: "top",
};

/**
 * Body is a type of valve body. ports are the angles its arms leave from, with 0 to
 * the right and 90 down, each with the key of its handle.
 */
interface Body {
  ports: Array<[angle: number, key: string]>;
  /** arms are the angles of arms that hold no handle, such as a breather's vent. */
  arms?: number[];
  /** seat is the key of a check valve's outlet, which sits at its flat end. */
  seat?: string;
  /** scale is the size of the arms inside a housing. */
  scale?: number;
  /** housing is a body drawn around the arms, such as a mass flow controller's. */
  housing?: boolean;
  /** stem is where the actuator's stem leaves the body. */
  stem?: number;
  mark?: () => Mark;
}

const TWO: Body["ports"] = [
  [180, "1"],
  [0, "2"],
];

const BODIES = {
  gate: { ports: TWO },
  ball: { ports: TWO, mark: () => ({ markup: inset(ring(L * 0.34)) }) },
  globe: { ports: TWO, mark: () => ({ markup: ink(ring(L * 0.15)) }) },
  butterfly: {
    ports: TWO,
    mark: () => {
      const h = H * 0.96;
      return {
        markup: inset(
          `M0 ${n(-h)}Q${n(L * 0.24)} 0 0 ${n(h)}Q${n(-L * 0.24)} 0 0 ${n(-h)}Z`,
        ),
        box: { x0: -L * 0.12, x1: L * 0.12, y0: -h, y1: h },
      };
    },
  },
  plug: {
    ports: TWO,
    mark: () => ({ markup: inset(rounded(0, 0, L * 0.36, L * 0.62, L * 0.06)) }),
  },
  diaphragm: {
    ports: TWO,
    stem: -L * 0.42,
    mark: () => ({
      markup: line(
        `M${n(-L * 0.4)} ${n(-L * 0.2)}Q0 ${n(-L * 0.64)} ${n(L * 0.4)} ${n(-L * 0.2)}`,
      ),
    }),
  },
  needle: {
    ports: TWO,
    mark: () => ({
      markup: ink(`M${n(-L * 0.3)} ${n(-L * 0.47)}H${n(L * 0.3)}L0 ${n(-L * 0.05)}Z`),
      box: { x0: -L * 0.3, x1: L * 0.3, y0: -L * 0.47, y1: -L * 0.05 },
    }),
  },
  check: { ports: [[180, "1"]], seat: "2" },
  breather: {
    ports: TWO,
    mark: () => {
      const r = L * 0.14;
      const [x, y] = [L * 0.86, L * 0.7];
      return {
        markup: ink(ring(r, -x, -y) + ring(r, x, y)),
        box: { x0: -x - r, x1: x + r, y0: -y - r, y1: y + r },
      };
    },
  },
  angle: {
    ports: [
      [90, "1"],
      [0, "2"],
    ],
  },
  three: {
    ports: [
      [90, "1"],
      [180, "2"],
      [0, "3"],
    ],
  },
  threeBall: {
    ports: [
      [90, "1"],
      [180, "2"],
      [0, "3"],
    ],
    mark: () => ({ markup: inset(ring(L * 0.34)) }),
  },
  four: {
    ports: [
      [180, "1"],
      [0, "2"],
      [270, "3"],
      [90, "4"],
    ],
    mark: () => {
      const r = L * 0.4;
      const arc =
        `M${n(-r)} 0A${n(r)} ${n(r)} 0 0 0 0 ${n(-r)}` +
        `M${n(r)} 0A${n(r)} ${n(r)} 0 0 0 0 ${n(r)}`;
      return { markup: inset(ring(r)) + line(arc) };
    },
  },
  mfc: { ports: TWO, scale: 0.62, housing: true, stem: -(H + 2.5) },
} as const satisfies Record<string, Body>;

/** BodyKind names a type of valve body. */
export type BodyKind = keyof typeof BODIES;

/** Point places an actuator handle. */
interface Point {
  x: number;
  y: number;
}

/** Drive is what an actuator draws above a valve's stem. */
interface Drive {
  /** lines are the stem and the other strokes that never fill. */
  lines: string;
  /** shape fills with the body to show the valve's state. */
  shape?: string;
  /** marks are strokes and ink drawn over the shape. */
  marks?: string;
  box: Box;
  /** top is the top of a mark whose box extends above it. */
  top?: number;
  /** handles are where signal lines meet the actuator. */
  handles: Partial<Record<ActuatorHandle, Point>>;
}

/** ActuatorHandle names where a signal line meets an actuator. */
type ActuatorHandle = "left" | "top" | "right" | "topLeft" | "topRight";

const coil = (y0: number, top: number): Drive => {
  const cy = top - COIL.height / 2;
  return {
    lines: `M0 ${n(y0)}V${n(top)}`,
    shape: rounded(0, cy, COIL.width, COIL.height, 1),
    box: { x0: -COIL.width / 2, x1: COIL.width / 2, y0: top - COIL.height, y1: y0 },
    handles: {
      left: { x: -COIL.width / 2, y: cy },
      top: { x: 0, y: top - COIL.height },
      right: { x: COIL.width / 2, y: cy },
      topLeft: { x: -COIL.width / 2, y: top - COIL.height },
      topRight: { x: COIL.width / 2, y: top - COIL.height },
    },
  };
};

const dome = (y0: number, top: number): Drive => ({
  lines: `M0 ${n(y0)}V${n(top)}`,
  shape:
    `M${n(-DOME)} ${n(top)}` +
    `A${n(DOME)} ${n(DOME * 0.9)} 0 0 1 ${n(DOME)} ${n(top)}Z`,
  box: { x0: -DOME, x1: DOME, y0: top - DOME * 0.9, y1: y0 },
  handles: {
    left: { x: -DOME, y: top },
    top: { x: 0, y: top - DOME * 0.9 },
    right: { x: DOME, y: top },
  },
});

/** sense draws a regulator's sense line from the point at, out to side, and down to
 * the top wall of the pipe there, pipe above the pipe's center. */
const sense = (at: Point, side: 1 | -1, pipe: number): string =>
  `M${n(at.x)} ${n(at.y)}H${n(side * (L + SENSE))}V${n(-pipe)}`;

// The box keeps the drop for a node at a scale of 1, so the frame keeps one size.
const senseBox = (side: 1 | -1): Box =>
  side === 1
    ? { x0: 0, x1: L + SENSE, y0: -PIPE, y1: 0 }
    : { x0: -(L + SENSE), x1: 0, y0: -PIPE, y1: 0 };

const spring = (y0: number): string => {
  const p = (dx: number, dy: number): string => `l${n(dx * S)} ${n(dy * S)}`;
  return (
    `M0 ${n(y0)}V${n(y0 - 5 * S)}` +
    `${p(4, -2)}${p(-8, -3)}${p(8, -3)}${p(-8, -3)}${p(4, -2)}`
  );
};

/** ACTUATORS draw what drives a valve, above a stem that leaves the body at y0. pipe is
 * how far the top wall of the valve's pipe sits above the body's center. */
const ACTUATORS = {
  none: (): Drive | null => null,
  solenoid: (y0: number): Drive => coil(y0, -STEM),
  pneumatic: (y0: number): Drive => dome(y0, -STEM),
  piston: (y0: number): Drive => {
    // A barrel between two end caps. Air under the piston lifts it, so it rides at
    // the top of its stroke while the valve is open and at the bottom while shut.
    const { width: w, height: h } = CYLINDER;
    const [bottom, top] = [-STEM, -STEM - h];
    const [lo, hi] = [bottom - CAP, top + CAP];
    const barrel = rounded(0, (lo + hi) / 2, w, lo - hi + 1, 0.5);
    const caps =
      rounded(0, lo + CAP / 2, w + 2 * LIP, CAP, 1) +
      rounded(0, top + CAP / 2, w + 2 * LIP, CAP, 1);
    const head = (y: number): string => rounded(0, y, w - 2.4, 4, 1);
    const [shut, open] = [lo - 2, lo - 2 - STROKE];
    const air = rounded(0, (open + 2.8 + lo) / 2, w, lo - open - 2.8, 0.2);
    return {
      lines: `M0 ${n(y0)}V${n(bottom)}`,
      marks:
        inset(barrel + caps) +
        tint(air, OPEN) +
        ink(head(shut), SHUT_CLASS) +
        ink(head(open), OPEN_CLASS),
      box: { x0: -w / 2 - LIP, x1: w / 2 + LIP, y0: top, y1: y0 },
      handles: {
        left: { x: -w / 2, y: shut },
        top: { x: 0, y: top },
        right: { x: w / 2, y: shut },
      },
    };
  },
  positioner: (y0: number): Drive => {
    // A positioner beside the dome holds the valve at its command: its bar shows the
    // command, a link carries air into the dome, and an arm feeds back the stem.
    const drive = dome(y0, -STEM);
    const { x, y, width: w, height: h } = POSITIONER;
    const cy = y + h / 2;
    const rise = (cy + STEM) / (DOME * 0.9);
    const edge = -DOME * Math.sqrt(Math.max(0, 1 - rise * rise));
    const bar = rounded(x + w / 2, cy, w - 7, 4.4, 0.6);
    return {
      ...drive,
      lines:
        `${drive.lines}M${n(x + w)} ${n(cy)}H${n(edge + 0.6)}` +
        `M${n(x + w * 0.72)} ${n(y + h)}L0 ${n(-STEM + 7)}`,
      marks: inset(rounded(x + w / 2, cy, w, h, 1.5)) + track(bar) + tint(bar, 0.85),
      box: union(drive.box, { x0: x, x1: x + w, y0: y, y1: y + h }),
      handles: { ...drive.handles, left: { x, y: cy } },
    };
  },
  motor: (y0: number): Drive => {
    const cy = -STEM - MOTOR;
    const [w, h] = [MOTOR * 0.9, MOTOR * 0.8];
    const letter =
      `M${n(-w / 2)} ${n(cy + h / 2)}V${n(cy - h / 2)}L0 ${n(cy + h / 6)}` +
      `L${n(w / 2)} ${n(cy - h / 2)}V${n(cy + h / 2)}`;
    return {
      lines: `M0 ${n(y0)}V${n(-STEM)}`,
      shape: ring(MOTOR, 0, cy),
      marks: line(letter),
      box: { x0: -MOTOR, x1: MOTOR, y0: cy - MOTOR, y1: y0 },
      handles: {
        left: { x: -MOTOR, y: cy },
        top: { x: 0, y: cy - MOTOR },
        right: { x: MOTOR, y: cy },
      },
    };
  },
  proportional: (y0: number): Drive => {
    // One arrow across the coil, corner to corner, its head out past the top corner.
    const drive = coil(y0, -STEM);
    const [ax, ay, bx, by] = [
      -COIL.width / 2,
      -STEM,
      COIL.width / 2,
      -STEM - COIL.height,
    ];
    const len = Math.hypot(bx - ax, by - ay);
    const [ux, uy] = [(bx - ax) / len, (by - ay) / len];
    const [nx, ny] = [-uy, ux];
    const [p0, p1] = [
      [ax - ux * 2.5 * S, ay - uy * 2.5 * S],
      [bx + ux * 1.5 * S, by + uy * 1.5 * S],
    ];
    const tip = [p1[0] + ux * 3.4 * S, p1[1] + uy * 3.4 * S];
    const w = 1.8 * S;
    const head =
      `M${n(tip[0])} ${n(tip[1])}L${n(p1[0] + nx * w)} ${n(p1[1] + ny * w)}` +
      `L${n(p1[0] - nx * w)} ${n(p1[1] - ny * w)}Z`;
    return {
      ...drive,
      marks: line(`M${n(p0[0])} ${n(p0[1])}L${n(p1[0])} ${n(p1[1])}`) + ink(head),
      top: Math.min(tip[1], p1[1] - ny * w),
      box: union(drive.box, {
        x0: p0[0],
        x1: tip[0] + w,
        y0: tip[1] - w,
        y1: p0[1],
      }),
    };
  },
  cryogenic: (y0: number): Drive => {
    // A long bonnet lifts the actuator clear of the cold body. It starts no lower than
    // the stem, which a diaphragm moves up to the top of its arc.
    const [top, b] = [-STEM * 2, 4];
    const base = Math.min(-L * 0.32, y0);
    const drive = dome(y0, top);
    return {
      ...drive,
      lines:
        `M0 ${n(y0)}V${n(base)}M${n(-b)} ${n(base)}V${n(top)}H${n(b)}V${n(base)}` +
        `M${n(-b * 2.2)} ${n(top + 6)}H${n(b * 2.2)}` +
        `M${n(-b * 2.2)} ${n(top + 12)}H${n(b * 2.2)}`,
    };
  },
  manual: (y0: number): Drive => ({
    lines: `M0 ${n(y0)}V${n(-L * 0.95)}M${n(-L * 0.55)} ${n(-L * 0.95)}H${n(L * 0.55)}`,
    box: { x0: -L * 0.55, x1: L * 0.55, y0: -L * 0.95, y1: y0 },
    handles: {},
  }),
  spring: (y0: number): Drive => ({
    lines: spring(y0),
    box: { x0: -4 * S, x1: 4 * S, y0: y0 - 18 * S, y1: y0 },
    handles: {},
  }),
  regulator: (y0: number, pipe: number): Drive => {
    const drive = dome(y0, -STEM);
    const at = { x: DOME * Math.sqrt(0.75), y: -STEM - DOME * 0.45 };
    return {
      ...drive,
      lines: drive.lines + sense(at, 1, pipe),
      box: union(drive.box, senseBox(1)),
      handles: { top: drive.handles.top },
    };
  },
  backPressure: (y0: number, pipe: number): Drive => {
    const drive = dome(y0, -STEM);
    const at = { x: -DOME * Math.sqrt(0.75), y: -STEM - DOME * 0.45 };
    return {
      ...drive,
      lines: drive.lines + sense(at, -1, pipe),
      box: union(drive.box, senseBox(-1)),
      handles: { top: drive.handles.top },
    };
  },
  manualRegulator: (y0: number, pipe: number): Drive => {
    const drive = ACTUATORS.regulator(y0, pipe);
    const lift = -STEM - DOME * 0.9;
    const top = lift - 6 * S;
    return {
      ...drive,
      lines:
        `${drive.lines}M0 ${n(lift)}V${n(top)}` +
        `M${n(-L * 0.42)} ${n(top)}H${n(L * 0.42)}`,
      box: union(drive.box, { x0: -L * 0.42, x1: L * 0.42, y0: top, y1: lift }),
      handles: { top: { x: 0, y: top } },
    };
  },
  electronic: (y0: number, pipe: number): Drive => {
    const drive = coil(y0, -STEM);
    const at = { x: COIL.width / 2, y: -STEM - COIL.height / 2 };
    return {
      ...drive,
      lines: drive.lines + sense(at, 1, pipe),
      box: union(drive.box, senseBox(1)),
    };
  },
  head: (y0: number): Drive => coil(y0, -STEM),
} as const satisfies Record<string, (y0: number, pipe: number) => Drive | null>;

/** ActuatorKind names what drives a valve. */
export type ActuatorKind = keyof typeof ACTUATORS;

/** DRIVEN are the actuators that a signal drives. */
const DRIVEN: ReadonlySet<ActuatorKind> = new Set([
  "solenoid",
  "pneumatic",
  "piston",
  "positioner",
  "motor",
  "proportional",
  "cryogenic",
  "electronic",
  "head",
]);

/** SENSED are the actuators whose sense line drops to the wall of the pipe. */
const SENSED: ReadonlySet<ActuatorKind> = new Set([
  "regulator",
  "backPressure",
  "manualRegulator",
  "electronic",
]);

/** DRAWN is how many drawings of one valve a sized valve keeps, newest first. */
const DRAWN = 8;

/** Keys sets the key of a valve's handles, by where each sits. A valve whose handles
 * had other keys before it was drawn from a body and actuator keeps them. */
export type Keys = Partial<Record<"left" | "top" | "right" | "in" | "out", string>>;

/** Family names the families whose states and commands a valve can take. */
type Family = Extract<Custom.FamilyKey, "valve" | "normallyOpenValve">;

/** Valve picks a body, an actuator, and the family of a built-in valve. */
export interface Valve {
  body: BodyKind;
  actuator: ActuatorKind;
  /** family gives the valve its states and commands. A valve with none is static. */
  family?: Family;
  keys?: Keys;
  /** extra are more handles on the actuator, kept for a valve whose stored pipes use
   * them, by key. */
  extra?: Record<string, ActuatorHandle>;
}

const BODY_PART: schematic.symbol.Part = {
  key: "body",
  name: "Body",
  selectors: [`.${BODY}`],
};

const ACTUATOR_PART: schematic.symbol.Part = {
  key: "actuator",
  name: "Actuator",
  selectors: [`.${ACTUATOR}`],
};

const SOLID_PART: schematic.symbol.Part = {
  key: "solid",
  name: "Solid",
  selectors: [`.${Custom.SOLID}`],
};

const OPEN_PART: schematic.symbol.Part = {
  key: "open",
  name: "Open",
  selectors: [`.${OPEN_CLASS}`],
};

const SHUT_PART: schematic.symbol.Part = {
  key: "shut",
  name: "Shut",
  selectors: [`.${SHUT_CLASS}`],
};

const ACTIVE = "active";

/**
 * travelLooks shows one of the two parts that mark the ends of an actuator's travel,
 * such as the two places of a piston: rest while the valve is at rest or has no state,
 * and driven while it is driven.
 */
const travelLooks = (rest: string, driven: string): schematic.symbol.Look[] => {
  const driving = { type: "equals" as const, state: ACTIVE, values: [1] };
  return [
    { key: driven, part: driven, hidden: true },
    { key: `${driven}_driven`, part: driven, when: driving, hidden: false },
    { key: rest, part: rest, when: driving, hidden: true },
  ];
};

/**
 * looksOf returns the parts and looks of a valve. The body fills while the valve is
 * open, and the actuator while it is driven: at once for a valve, and the other way
 * round at rest for a normally open valve. A part of the actuator that shows one end
 * of its travel, such as a piston, shows only while the valve is at that end.
 */
const looksOf = (
  family: Family | undefined,
  markup: string,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const actuator = markup.includes(ACTUATOR);
  const solid = markup.includes(Custom.SOLID);
  const travel = markup.includes(OPEN_CLASS);
  const parts = [
    BODY_PART,
    ...(actuator ? [ACTUATOR_PART] : []),
    ...(solid ? [SOLID_PART] : []),
    ...(travel ? [OPEN_PART, SHUT_PART] : []),
  ];
  if (family == null)
    return {
      parts,
      looks: [
        Custom.NODE_STROKE_LOOK,
        ...(solid ? [{ key: "solid", part: SOLID_PART.key, fill: Custom.NODE }] : []),
        ...(travel ? [{ key: OPEN_PART.key, part: OPEN_PART.key, hidden: true }] : []),
      ],
    };
  const open = family === "normallyOpenValve" ? 0 : 1;
  return {
    parts,
    looks: [
      Custom.STROKE_LOOK,
      Custom.createFillLook(open, BODY_PART.key),
      ...(actuator ? [Custom.createFillLook(1, ACTUATOR_PART.key)] : []),
      ...(solid
        ? [
            {
              key: "solid",
              part: SOLID_PART.key,
              fill: Custom.ENTRY,
            },
          ]
        : []),
      ...(travel
        ? open === 1
          ? travelLooks(SHUT_PART.key, OPEN_PART.key)
          : travelLooks(OPEN_PART.key, SHUT_PART.key)
        : []),
    ],
  };
};

/** MARGIN is the room around a drawing for half its stroke. */
const MARGIN = 1.5;

/** Drawn is a valve drawn at one size. */
interface Drawn {
  spec: schematic.symbol.Spec;
  dimensions: dimensions.Dimensions;
  /** anchor is the center of the body, as a share of the drawing's size. */
  anchor: xy.XY;
}

/**
 * layout draws a valve's body's arms, its mark, and its actuator, k times their size,
 * with a handle at the end of each arm and on each side of the actuator. pipe is how
 * far the top wall of its pipe sits above the body's center, in the units of a body
 * of half length L. Strokes keep their width at any size.
 */
const layout = (
  { body: kind, actuator, family, keys = {}, extra = {} }: Valve,
  k: number,
  pipe: number = PIPE,
): Drawn => {
  const b: Body = BODIES[kind];
  const l = L * (b.scale ?? 1);
  const angles = [...b.ports.map(([a]) => a), ...(b.arms ?? [])];
  // The frame follows the sharp corners. The cubic in arm reaches 0.464 of its length
  // at each rounded corner. A check valve's seat spans the full height, and a round
  // join keeps the tip from poking through the seat.
  const arms = (h: number) => angles.map((a) => armBox(l, a, h)).reduce(union);
  let box = arms(l * SLOPE);
  let visible = b.seat == null ? arms(l * 0.464) : box;
  const include = (part: Box, outline = part) => {
    box = union(box, part);
    visible = union(visible, outline);
  };
  const housed = b.housing === true;
  // The housing holds the medium for the arms inside it.
  const drawArm = (d: string): string =>
    housed ? opened(d, OPEN, b.seat != null) : body(d, b.seat != null);
  let shapes = angles.map((a) => drawArm(arm(l, a))).join("");
  if (b.seat != null) shapes += line(`M0 ${n(-H)}V${n(H)}`);
  if (housed) {
    const h = H + 2.5;
    shapes = body(rounded(0, 0, 2 * L, 2 * h, 3)) + shapes;
    include({ x0: -L, x1: L, y0: -h, y1: h });
  }
  const drive = ACTUATORS[actuator](b.stem ?? 0, pipe);
  if (drive != null) {
    shapes += line(drive.lines);
    if (drive.shape != null) shapes += actuated(drive.shape);
    shapes += drive.marks ?? "";
    include(drive.box, { ...drive.box, y0: drive.top ?? drive.box.y0 });
  }
  const mark = b.mark?.();
  if (mark != null) {
    shapes += mark.markup;
    if (mark.box != null) include(mark.box);
  }
  // The drawing's box is its box at size 1, grown or shrunk about the body's center
  // just enough to hold the shapes and half their stroke. The body's center then sits
  // at the same share of the box at every size, where the frame anchors it.
  const fit = (lo: number, hi: number): [number, number] => {
    const f = Math.max(
      (MARGIN - lo * k) / (MARGIN - lo),
      (hi * k + MARGIN) / (hi + MARGIN),
    );
    return [f * (lo - MARGIN), f * (hi + MARGIN)];
  };
  const [x0, x1] = fit(box.x0, box.x1);
  const [y0, y1] = fit(box.y0, box.y1);
  const [w, h] = [x1 - x0, y1 - y0];
  const at = (x: number, y: number) => ({
    x: n(((x * k - x0) / w) * 1e6) / 1e6,
    y: n(((y * k - y0) / h) * 1e6) / 1e6,
  });
  const handles: schematic.symbol.Handle[] = b.ports.map(([a, key]) => {
    const rad = (a * Math.PI) / 180;
    const role = a === 180 ? "in" : a === 0 && b.ports.length === 2 ? "out" : undefined;
    return {
      key: (role != null ? keys[role] : undefined) ?? key,
      position: at(L * Math.cos(rad), L * Math.sin(rad)),
      orientation: SIDE[a],
    };
  });
  if (b.seat != null)
    handles.push({ key: keys.out ?? b.seat, position: at(0, 0), orientation: "right" });
  if (drive != null) {
    let next = handles.length + 1;
    for (const side of ["left", "top", "right"] as const) {
      const p = drive.handles[side];
      if (p == null) continue;
      handles.push({
        key: keys[side] ?? String(next++),
        position: at(p.x, p.y),
        orientation: side,
      });
    }
    for (const [key, side] of Object.entries(extra)) {
      const p = drive.handles[side];
      if (p != null)
        handles.push({
          key,
          position: at(p.x, p.y),
          orientation:
            side === "topLeft" ? "left" : side === "topRight" ? "right" : side,
        });
    }
  }
  const scaled = k === 1 ? "" : ` scale(${n(k * 1e4) / 1e4})`;
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n(w)} ${n(h)}">` +
    `<g transform="translate(${n(-x0)} ${n(-y0)})${scaled}">${shapes}</g></svg>`;
  return {
    spec: Custom.createBuiltin({
      svg,
      handles,
      family,
      padding: {
        left: n(visible.x0 * k - MARGIN - x0),
        right: n(x1 - visible.x1 * k - MARGIN),
        top: n(visible.y0 * k - MARGIN - y0),
        bottom: n(y1 - visible.y1 * k - MARGIN),
        keepFrame: true,
      },
      ...looksOf(family, shapes),
    }),
    dimensions: { width: n(w), height: n(h) },
    anchor: at(0, 0),
  };
};

/**
 * LEAST is the least half length of a valve in pixels, so that it reads and takes a
 * click on the thinnest pipe: 30 across with a driven actuator, 26 for a hand, check,
 * or self-acting valve.
 */
const LEAST = { driven: 15, other: 13 };

/** scaleFor returns the size a valve draws at on a pipe of outer width tube, with a
 * half length of at least least pixels. Built-in drawings show at BASE_SCALE of their
 * units. */
const scaleFor = (tube: number, least: number): number =>
  Math.max(REACH * tube, least) / (L * Primitive.BASE_SCALE);

/** sized returns a valve that draws for the width of its pipe. The body's center stays
 * at the same point of the box valves had before they sized to their pipes. */
export const sized = (valve: Valve): Custom.Sized => {
  const full = layout(valve, 1);
  const least = DRIVEN.has(valve.actuator) ? LEAST.driven : LEAST.other;
  const sensed = SENSED.has(valve.actuator);
  // A valve draws for few pipe widths, so it keeps its last few drawings. A resize
  // drag changes the scale on each step, and only a sense line draws for the scale.
  const drawn = new Map<string, schematic.symbol.Spec>();
  return {
    frame: { dimensions: full.dimensions, anchor: full.anchor },
    draw: (tubes, scale = 1) => {
      const tube = Custom.widest(tubes) ?? Tube.DEFAULT_WIDTH;
      const k = scaleFor(tube, least);
      // A sense line drops to the wall of the pipe, which keeps its width at any scale.
      const px = k * Primitive.BASE_SCALE * Primitive.resolveScale(scale);
      const pipe = sensed ? n(tube / (2 * px)) : PIPE;
      const key = `${tube} ${pipe}`;
      let spec = drawn.get(key);
      if (spec == null) {
        spec = layout(valve, k, pipe).spec;
        const oldest = drawn.keys().next();
        if (drawn.size >= DRAWN && oldest.done !== true) drawn.delete(oldest.value);
      } else drawn.delete(key);
      drawn.set(key, spec);
      return spec;
    },
  };
};
