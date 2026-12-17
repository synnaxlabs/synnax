// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { dimensions, location } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = Sketch.Point;

const { WALL } = Tube;
/** BODY is the spool that most kinds swell into: its half length and half height. */
const BODY = { x: 18, y: 9.5 };
/** BORE is how strongly the medium tints a meter's bore: as strongly as it tints the
 * bore of a pipe, so the meter's bore runs on from its pipe's. */
const BORE = 0.28;
/**
 * LAP is how far a meter's walls and bore run on past each port, in pixels on the
 * screen at any width and scale. A pipe ends half a pixel out of the port, and its ends
 * look starts a pixel further on, so the meter draws over the end of its pipe with no
 * seam and covers none of the look.
 */
const LAP = 1;
/** KEPT is how many drawings each meter keeps. */
const KEPT = 32;

/** WALL_CLASS marks the walls that hold the medium, and the other strokes in the node's
 * color. */
const WALL_CLASS = "pluto-meter__wall";
/** READING marks the bar of the head's display, which fills with the flow. */
const READING = "pluto-meter__reading";
/** MOVER marks the part that the flow moves to its place: a rotameter's float, or the
 * cone of a variable area meter. */
const MOVER = "pluto-meter__mover";

const n = (v: number): number => Math.round(v * 100) / 100;

const polyline = (pts: Point[]): string =>
  pts.map(([x, y], i) => `${i === 0 ? "M" : "L"}${n(x)} ${n(y)}`).join("");

/** dot is a circle of radius r at (x, y). */
const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** F paints shapes in the steel in front. */
const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/** walls strokes d in the node's color, w wide. extra holds more attributes, each with
 * a leading space. */
const walls = (
  d: string,
  w: number = WALL,
  cap: "round" | "butt" = "round",
  extra: string = "",
): string => Sketch.stroke(d, Sketch.COLOR, w, { cap, className: WALL_CLASS, extra });

/** solid fills d in the node's color. */
const solid = (d: string): string => Sketch.fill(d, Sketch.COLOR, Custom.SOLID);

/** tint fills d with the medium, as it tints a pipe's bore. */
const tint = (d: string): string =>
  Sketch.fill(d, Sketch.COLOR, Custom.SOLID, ` fill-opacity="${BORE}"`);

/** casing paints the inside of a body that its pipe opens with the ground, then the
 * medium, and strokes its walls. */
const casing = ({ walls: w, outline }: Sketch.Opened): string =>
  Sketch.fill(outline, Sketch.GROUND) + tint(outline) + walls(w);

/** The inlet then outlet diameters in pixels, and the distance to the center of
 * each wall in drawing units. */
interface Pipe {
  widths: [number, number];
  half: [number, number];
  room: number;
  lap: number;
  px: number;
}

/** inset moves a port on an axis through the origin lap toward the origin. */
const inset = ([x, y]: Point, lap: number): Point => [
  x - Math.sign(x) * lap,
  y - Math.sign(y) * lap,
];

/** Through names the axis that a pipe runs through a body along. */
type Through = "x" | "y";

/**
 * through cuts a pipe through the closed outline pts, along x or along y. Its walls run
 * past its ports. The ports run left then right, or bottom then top.
 */
const through = (
  pts: Point[],
  { half, room, lap }: Pipe,
  along: Through = "x",
): Sketch.Opened => {
  const sides: location.Outer[] = along === "x" ? ["left", "right"] : ["bottom", "top"];
  const opened = Sketch.open(
    pts,
    sides.map((side, i) => {
      const portSize = 2 * half[i] + WALL;
      const size = 2 * Math.min(half[i], room) + WALL;
      const opening = { side, at: 0, size, reach: Sketch.FILLET + lap };
      // Shorten the fillet to leave space for a wider pipe to taper at its port.
      return portSize > size
        ? { ...opening, portSize, fillet: Sketch.FILLET / 2 }
        : opening;
    }),
  );
  return { ...opened, ports: opened.ports.map((p) => inset(p, lap)) };
};

/** spool is the swelled body that most kinds share, opened by its pipe. */
const spool = (pipe: Pipe): Sketch.Opened =>
  through(Sketch.boxPoints(0, 0, 2 * BODY.x, 2 * BODY.y, 3), pipe);

/** circle is the closed outline of a circle of radius r at c, clockwise. */
const circle = (c: Point, r: number): Point[] =>
  Sketch.arcPoints(c, r, r, -Math.PI, Math.PI, 97).slice(0, -1);

/** Mover is a part that the flow moves to its place. */
interface Mover {
  /** name is the name of its part. */
  name: string;
  /** travel is how far it moves at the top of its range, in pixels. */
  travel: Point;
}

/** Meter is a meter drawn in pixels, with the axis of its pipe through the origin. */
interface Meter extends Sketch.Box {
  shapes: string;
  /** handles place handles 1 to 4 and the side each leaves from. */
  handles: Sketch.Handle[];
  mover?: Mover;
}

/** Kind draws a kind of meter for its pipe. */
interface Kind {
  draw: (pipe: Pipe) => Meter;
  /** room is the widest half opening the body holds. */
  room: number;
}

/** BOTTOM is how far below its axis a spool's outline reaches. */
const BOTTOM = BODY.y + WALL / 2;

/** inline returns the handles of a meter that its pipe runs through along x: 1 and 2
 * at the ports, 3 on top of its head at hx, and 4 under its body. */
const inline = (
  o: Sketch.Opened,
  [hx, top]: Point,
  bottom: number = BOTTOM,
): Sketch.Handle[] => [
  ["1", "left", o.ports[0]],
  ["2", "right", o.ports[1]],
  ["3", "top", [hx, top]],
  ["4", "bottom", [0, bottom]],
];

/** headTop is the top of a head on a neck from y up, and half its stroke. */
const headTop = (y: number): number => y - Sketch.HEAD - 0.5;

/** onSpool draws a meter whose body is the spool, with inside drawn in it and its head
 * on top. */
const onSpool = (pipe: Pipe, inside: string): Meter => {
  const o = spool(pipe);
  const top = headTop(-BODY.y);
  return {
    shapes: casing(o) + inside + Sketch.head(0, -BODY.y, READING),
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: top,
    y1: BOTTOM,
    handles: inline(o, [0, top]),
  };
};

/** general draws the spool and its head, with nothing to show inside. */
const general: Kind["draw"] = (pipe) => onSpool(pipe, "");

/** CORIOLIS is how far from its center a Coriolis meter's pipe meets it. */
const CORIOLIS = 26;

/**
 * coriolis draws the line climbing through a bent measuring tube in its housing and
 * dropping back to the axis. The tube keeps the width of its pipe while its bends hold
 * it, and narrows to them on a node scaled down past that, so it never folds over a
 * bend or leaves its housing.
 */
const coriolis: Kind["draw"] = ({ lap, widths, px }) => {
  const [x, top, r] = [12, -25, 6];
  const width = n(Math.min(Math.max(...widths), 2 * r * px));
  const bore = Math.max(width / 2, width - 2 * WALL);
  const end = n(CORIOLIS + lap);
  // A transition fits on the straight leg between the port and the first bend.
  const join = x + r + 2;
  const [left, right] = widths.map((w) => (w === width ? end : join));
  const tapers = (inner: boolean): string =>
    widths
      .map((w, i) => {
        if (w === width) return "";
        const sign = i === 0 ? -1 : 1;
        const a = n((inner ? bore : width) / (2 * px));
        const b = n((w / 2 - (inner ? WALL : 0)) / px);
        const start = n(sign * (join - Math.min(1, lap) * (inner ? 2 : 1)));
        return (
          `M${sign * end} ${-b}H${sign * CORIOLIS}L${sign * join} ${-a}H${start}` +
          `V${a}H${sign * join}L${sign * CORIOLIS} ${b}H${sign * end}Z`
        );
      })
      .join("");
  const outer = tapers(false);
  const inner = tapers(true);
  const d =
    `M${-left} 0H${-x - r}Q${-x} 0 ${-x} ${-r}V${top + r}` +
    `Q${-x} ${top} ${-x + r} ${top}H${x - r}Q${x} ${top} ${x} ${top + r}V${-r}` +
    `Q${x} 0 ${x + r} 0H${right}`;
  const housing = {
    ...Sketch.plate(-19, top - 7, 38, 13 - top, 8),
    lit: "M-11 -31.4H11",
  };
  const head = headTop(top - 7);
  return {
    shapes:
      F(housing) +
      walls(d, width, "butt") +
      Sketch.stroke(d, Sketch.GROUND, bore, { cap: "butt" }) +
      walls(d, bore, "butt", ` stroke-opacity="${BORE}"`) +
      (outer && solid(outer) + Sketch.fill(inner, Sketch.GROUND) + tint(inner)) +
      F(Sketch.plate(-3.5, top - 4.5, 7, 3, 0.75)) +
      Sketch.head(0, top - 7, READING),
    x0: -end,
    x1: end,
    y0: head,
    y1: 6.5,
    handles: [
      ["1", "left", [-CORIOLIS, 0]],
      ["2", "right", [CORIOLIS, 0]],
      ["3", "top", [0, head]],
      ["4", "bottom", [0, 6.5]],
    ],
  };
};

/** magnetic draws a lined spool with a field coil above and below the bore. The field
 * crosses the bore between them. */
const magnetic: Kind["draw"] = (pipe) => {
  const coils = [-BODY.y + 1.6, BODY.y - 6.2];
  const ticks = coils
    .flatMap((y) => [-8, -4, 0, 4, 8].map((x) => `M${x} ${n(y + 1.2)}V${n(y + 3.4)}`))
    .join("");
  const field = [-6, 0, 6].map((x) => `M${x} -3.2V3.2`).join("");
  return onSpool(
    pipe,
    F(...coils.map((y) => Sketch.plate(-12, y, 24, 4.6, 1))) +
      Sketch.stroke(ticks, Sketch.STEEL.lit, 1, { cap: "butt" }) +
      walls(field, 1, "butt", ' stroke-dasharray="1 1.6" opacity="0.8"'),
  );
};

/** BLADE is how far a turbine's blades reach from its axis, past which the vanes hold
 * them. */
const BLADE = BODY.y - 0.9;

/** blades is the path of a turbine's helical blades, seen from the side as they pass
 * across the bore, cut where their round ends would pass BLADE. */
const blades = (): string => {
  const reach = BLADE - 0.7;
  let d = "";
  for (let v = -24; v <= 24; v += 3.6) {
    const [ya, yb] = [v + 1.5, v - 1.5];
    const t0 = Math.max(0, (ya - reach) / (ya - yb));
    const t1 = Math.min(1, (ya + reach) / (ya - yb));
    if (t1 <= t0) continue;
    const at = (t: number): string => `${n(-2.6 + 5.2 * t)} ${n(ya - 3 * t)}`;
    d += `M${at(t0)}L${at(t1)}`;
  }
  return d;
};

/** turbine draws a rotor on a shaft along the axis, held by vanes at each end. Seen
 * from the side, its helical blades cross the bore. */
const turbine: Kind["draw"] = (pipe) =>
  onSpool(
    pipe,
    walls(`M-13 ${-BLADE}V${BLADE}M13 ${-BLADE}V${BLADE}`, 1.4, "butt") +
      solid(Sketch.rounded(0, 0, 24, 3, 1.5)) +
      Sketch.stroke(blades(), Sketch.REST, 1.4) +
      Sketch.fill(Sketch.rounded(0, 0, 9, 5, 1.6), Sketch.REST),
  );

/** vortex draws a bluff bar across the bore, which sheds vortices by turns above and
 * below it. */
const vortex: Kind["draw"] = (pipe) =>
  onSpool(
    pipe,
    solid(
      `${polyline([
        [-10, -BODY.y + 1],
        [-7, -BODY.y + 1],
        [-8, BODY.y - 1],
        [-9, BODY.y - 1],
      ])}Z`,
    ),
  );

/** ultrasonic draws two transducers on the wall, across the bore from each other, and
 * the slant path that sound pulses cross between them. */
const ultrasonic: Kind["draw"] = (pipe) => {
  const o = spool(pipe);
  const top = headTop(-BODY.y);
  return {
    shapes:
      casing(o) +
      walls(`M-10 ${-BODY.y + 1}L10 ${BODY.y - 1}`, 0.8, "round", ' opacity="0.6"') +
      F(
        Sketch.plate(-13, -BODY.y - 6.5, 6, 5, 1),
        Sketch.plate(7, BODY.y + 1.5, 6, 5, 1),
      ) +
      Sketch.head(3, -BODY.y, READING),
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: top,
    y1: BODY.y + 7,
    handles: inline(o, [3, top]),
  };
};

/**
 * thermal draws a mass flow meter: a laminar element in the bore, and a thin sensor
 * tube above it that a small part of the flow passes through, between two heater
 * coils.
 */
const thermal: Kind["draw"] = (pipe) => {
  const o = spool(pipe);
  const y = -BODY.y - 8;
  const tube =
    `M-10 ${-BODY.y + 1}V${y + 3}Q-10 ${y} -7 ${y}H7Q10 ${y} 10 ${y + 3}` +
    `V${-BODY.y + 1}`;
  const element = [-2.4, 0, 2.4].map((v) => `M-6 ${v}H6`).join("");
  const coils = [-4.5, 4.5]
    .flatMap((x) =>
      [-1.5, 0, 1.5].map(
        (d) => `M${n(x + d - 0.9)} ${y - 3}L${n(x + d + 0.9)} ${y + 3}`,
      ),
    )
    .join("");
  const top = headTop(y - 2.5);
  return {
    shapes:
      casing(o) +
      walls(element, 1, "butt") +
      walls(tube, 4) +
      Sketch.stroke(tube, Sketch.GROUND, 1.6) +
      walls(tube, 1.6, "round", ` stroke-opacity="${BORE}"`) +
      Sketch.stroke(coils, Sketch.REST, 1.2) +
      Sketch.head(0, y - 2.5, READING),
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: top,
    y1: BOTTOM,
    handles: inline(o, [0, top]),
  };
};

/**
 * twin is the closed outline of two round chambers of radius r, g above and below the
 * axis, that overlap at the axis, clockwise.
 */
const twin = (g: number, r: number): Point[] => {
  const pinch = Math.atan2(g, Math.sqrt(r * r - g * g));
  return [
    ...Sketch.arcPoints([0, -g], r, r, -Math.PI - pinch, pinch, 49),
    ...Sketch.arcPoints([0, g], r, r, -pinch, Math.PI + pinch, 49).slice(1, -1),
  ];
};

/** oval draws two oval gears in mesh, a quarter turn apart, in two round chambers. */
const oval: Kind["draw"] = (pipe) => {
  const [rx, ry] = [8.2, 5];
  const g = (rx + ry) / 2;
  const r = rx + 1.8;
  const o = through(twin(g, r), pipe);
  const ellipse = (cx: number, cy: number, ax: number, ay: number): string =>
    `M${n(cx - ax)} ${n(cy)}A${ax} ${ay} 0 1 0 ${n(cx + ax)} ${n(cy)}` +
    `A${ax} ${ay} 0 1 0 ${n(cx - ax)} ${n(cy)}Z`;
  const arm = rx - 2.5;
  const top = headTop(-g - r);
  const bottom = g + r + WALL / 2;
  return {
    shapes:
      casing(o) +
      Sketch.stroke(ellipse(0, -g, rx, ry) + ellipse(0, g, ry, rx), Sketch.REST, 1.6) +
      Sketch.stroke(
        `M${-arm} ${-g}H${arm}M0 ${n(g - arm)}V${n(g + arm)}`,
        Sketch.REST,
        1,
      ) +
      Sketch.fill(dot(0, -g, 1.4) + dot(0, g, 1.4), Sketch.REST) +
      Sketch.head(0, -g - r, READING),
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: top,
    y1: bottom,
    handles: inline(o, [0, top], bottom),
  };
};

/** piston draws a ring piston in a round chamber, around a hub and beside a
 * partition. */
const piston: Kind["draw"] = (pipe) => {
  const R = 13;
  const r = 7.6;
  const gap = 0.32;
  const [gx, gy] = [n(r * Math.sin(gap)), n(r * Math.cos(gap))];
  const o = through(circle([0, 0], R), pipe);
  const top = headTop(-R);
  const bottom = R + WALL / 2;
  return {
    shapes:
      casing(o) +
      walls(`M0 ${-R + 1}V-3`, 1.6, "butt") +
      walls(dot(0, 0, 3), 1.4) +
      Sketch.stroke(`M${gx} ${-gy}A${r} ${r} 0 1 1 ${-gx} ${-gy}`, Sketch.REST, 2) +
      Sketch.head(0, -R, READING),
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: top,
    y1: bottom,
    handles: inline(o, [0, top], bottom),
  };
};

/** FLOAT is how far a rotameter's float rises from its seat at the top of its range. */
const FLOAT = 22;

/**
 * rotameter draws a tapered glass tube that stands upright, wide at its outlet on top,
 * with a float that rides higher as the flow grows. Its pipe runs in at the bottom and
 * out at the top, so handles 1 and 4 sit at its inlet, and 2 and 3 at its outlet.
 */
const rotameter: Kind["draw"] = (pipe) => {
  const o = through(Sketch.boxPoints(0, 0, 2 * BODY.y, 48, 2), pipe, "y");
  const glass = "M-3.6 17L-7 -17H7L3.6 17Z";
  const ticks = [0, 1, 2, 3, 4]
    .map((i) => {
      const y = 12 - 5.5 * i;
      const x = n(3.6 + (3.4 * (17 - y)) / 34);
      return `M${n(x + 1.6)} ${n(y)}H${n(x + (i % 2 === 1 ? 3.2 : 4.4))}`;
    })
    .join("");
  const [bottom, top] = o.ports;
  return {
    shapes:
      casing(o) +
      Sketch.fill(glass, Sketch.GROUND) +
      tint(glass) +
      Sketch.fill("M0 18L-2.3 12.8V11.2H2.3V12.8Z", Sketch.REST, MOVER) +
      walls(glass, 1) +
      Sketch.stroke(ticks, Sketch.REST, 1, { cap: "butt" }) +
      F(
        Sketch.plate(-BODY.y, -23.5, 2 * BODY.y, 7, 1.5),
        Sketch.plate(-BODY.y, 16.5, 2 * BODY.y, 7, 1.5),
      ),
    x0: -10.7,
    x1: 10.7,
    y0: top[1] - pipe.lap - WALL / 2,
    y1: bottom[1] + pipe.lap + WALL / 2,
    handles: [
      ["1", "bottom", bottom],
      ["2", "top", top],
      ["3", "top", top],
      ["4", "bottom", bottom],
    ],
    mover: { name: "Float", travel: [0, -FLOAT] },
  };
};

/** CONE is how far a variable area meter's cone moves back from its orifice at the top
 * of its range. */
const CONE = 7;

/** variable draws a spring loaded variable area meter: a cone in an orifice that the
 * flow pushes back against a spring. The farther back, the more flow. */
const variable: Kind["draw"] = (pipe) => {
  const spring = Array.from({ length: 8 }, (_, i): Point => [
    -2 + (15.5 * i) / 7,
    i === 0 || i === 7 ? 0 : i % 2 === 1 ? -2.6 : 2.6,
  ]);
  const meter = onSpool(
    pipe,
    walls(`M-3 ${-BODY.y + 1}V-4.6M-3 ${BODY.y - 1}V4.6`, 2, "butt") +
      Sketch.stroke(polyline(spring), Sketch.REST, 1) +
      walls(`M14 ${-BODY.y + 1}V${BODY.y - 1}`, 1.4, "butt") +
      Sketch.fill("M-10 0L-3 -4.2V4.2Z", Sketch.REST, MOVER),
  );
  return { ...meter, mover: { name: "Cone", travel: [CONE, 0] } };
};

/** dp draws the two impulse lines from taps at xs, on walls at the heights ys, up to a
 * differential pressure transmitter: a capsule block and the head above it. It
 * returns the shapes and the top of the head. */
const dp = (
  [xa, xb]: Point,
  [ya, yb]: Point,
  px: number,
): { shapes: string; top: Point } => {
  const shoulder = 3;
  const { outer, inner } = Tube.impulse(2 * shoulder * px);
  const y = -BODY.y - 9;
  const cx = (xa + xb) / 2;
  const tube = (x: number, y0: number): string => `M${n(x)} ${n(y0)}V${y}`;
  const inset = WALL / (2 * px);
  return {
    shapes:
      walls(tube(xa, ya) + tube(xb, yb), outer, "butt") +
      Sketch.stroke(tube(xa, ya + inset) + tube(xb, yb + inset), Sketch.GROUND, inner, {
        cap: "butt",
      }) +
      F(Sketch.plate(xa - shoulder, y - 3.5, xb - xa + 2 * shoulder, 5, 1)) +
      Sketch.head(cx, y - 3.5, READING),
    top: [cx, headTop(y - 3.5)],
  };
};

/** onDP draws a meter whose body is the spool, with inside drawn in it and a
 * differential pressure transmitter on taps at xs. */
const onDP = (pipe: Pipe, inside: string, xs: Point): Meter => {
  const o = spool(pipe);
  const t = dp(xs, [-BODY.y, -BODY.y], pipe.px);
  return {
    shapes: casing(o) + inside + t.shapes,
    x0: o.ports[0][0] - pipe.lap - WALL / 2,
    x1: o.ports[1][0] + pipe.lap + WALL / 2,
    y0: t.top[1],
    y1: BOTTOM,
    handles: inline(o, t.top),
  };
};

/** orifice draws a plate across the bore with a tap on each side of it. */
const orifice: Kind["draw"] = (pipe) =>
  onDP(pipe, walls(`M0 ${-BODY.y + 1}V-3M0 ${BODY.y - 1}V3`, 2.2, "butt"), [-6, 6]);

/** nozzle draws a flow nozzle: the bore curves in to a throat, with taps before it and
 * at it. */
const nozzle: Kind["draw"] = (pipe) => {
  const lip = (k: number): string =>
    `M-7 ${n(k * (BODY.y - 0.8))}Q-6.5 ${n(k * 3.2)} -1 ${n(k * 3.2)}H3.5` +
    `V${n(k * (BODY.y - 0.8))}Z`;
  return onDP(pipe, solid(lip(-1) + lip(1)), [-10, 6]);
};

/** ease rises smoothly from 0 at a to 1 at b. */
const ease = (a: number, b: number, x: number): number => {
  const k = Math.min(1, Math.max(0, (x - a) / (b - a)));
  return k * k * (3 - 2 * k);
};

/** VENTURI is the half length of a venturi, from its center to each port. */
const VENTURI = 24;

/**
 * venturi draws the pipe itself narrowing in a short cone to a throat and widening
 * back in a long one, with taps at the inlet and at the throat.
 */
const venturi: Kind["draw"] = ({ half, lap, room, px }) => {
  const [a, b] = half.map((h) => Math.min(h, room));
  const t = Math.min(a, b) * 0.55;
  const h = (x: number): number =>
    a +
    (half[0] - a) * ease(-19, -VENTURI, x) -
    (a - t) * ease(-16, -7, x) +
    (b - t) * ease(-2, 18, x) +
    (half[1] - b) * ease(18, VENTURI, x);
  const reach = VENTURI + lap;
  const count = 2 * Math.ceil(reach);
  const xs = Array.from(
    { length: count + 1 },
    (_, k) => -reach + (2 * reach * k) / count,
  );
  const top = xs.map((x): Point => [x, -h(x)]);
  const bottom = xs.map((x): Point => [x, h(x)]);
  const o: Sketch.Opened = {
    walls: polyline(top) + polyline(bottom),
    outline: `${polyline([...top, ...bottom.toReversed()])}Z`,
    ports: [
      [-VENTURI, 0],
      [VENTURI, 0],
    ],
    points: [],
  };
  const tap = dp([-19, -4.5], [-a, -t], px);
  const low = h(0) + WALL / 2;
  return {
    shapes: casing(o) + tap.shapes,
    x0: -reach - WALL / 2,
    x1: reach + WALL / 2,
    y0: tap.top[1],
    y1: Math.max(...half) + WALL / 2,
    handles: inline(o, tap.top, low),
  };
};

/** KINDS draw each kind of flowmeter. */
const KINDS = {
  general: { draw: general, room: 6 },
  coriolis: { draw: coriolis, room: 6 },
  magnetic: { draw: magnetic, room: 6 },
  turbine: { draw: turbine, room: 6 },
  vortex: { draw: vortex, room: 6 },
  ultrasonic: { draw: ultrasonic, room: 6 },
  thermal: { draw: thermal, room: 6 },
  oval: { draw: oval, room: 6 },
  piston: { draw: piston, room: 9 },
  rotameter: { draw: rotameter, room: 6 },
  variable: { draw: variable, room: 6 },
  orifice: { draw: orifice, room: 6 },
  nozzle: { draw: nozzle, room: 6 },
  venturi: { draw: venturi, room: 9 },
} as const satisfies Record<string, Kind>;

/** KindName names a kind of flowmeter. */
export type KindName = keyof typeof KINDS;

/** VALUE is the key of the number state that holds the flow a meter reads. */
const VALUE = "value";

const STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of a meter whose drawing is shapes, in a box of
 * dims. The medium and the walls take the node's color, the head's display fills from
 * the left with the flow, and a part that the flow moves goes as far as travel at the
 * top of the flow's range.
 */
const looksOf = (
  shapes: string,
  dims: dimensions.Dimensions,
  mover?: Mover,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  if (shapes.includes(Custom.SOLID)) {
    parts.push(part("solid", "Medium", Custom.SOLID));
    looks.push({ key: "solid", part: "solid", fill: Custom.NODE });
  }
  parts.push(part("wall", "Walls", WALL_CLASS));
  looks.push({ key: "wall", part: "wall", stroke: Custom.NODE });
  if (shapes.includes(READING)) {
    parts.push(part("reading", "Reading", READING));
    looks.push({
      key: "reading",
      part: "reading",
      stroke: Custom.NODE,
      motion: { type: "level", state: VALUE, side: "left" },
    });
  }
  if (mover != null) {
    const [x, y] = mover.travel;
    parts.push(part("mover", mover.name, MOVER));
    looks.push({
      key: "mover",
      part: "mover",
      motion: {
        type: "move",
        state: VALUE,
        from: { x: 0, y: 0 },
        to: { x: n((x / dims.width) * 1e4) / 1e4, y: n((y / dims.height) * 1e4) / 1e4 },
      },
    });
  }
  return { parts, looks };
};

/**
 * layout lays out a meter drawn at k times its size in a box centered on its center,
 * so the center of the box it keeps stays on its pipe's axis. Its strokes keep their
 * width.
 */
const layout = (meter: Meter, k: number): schematic.symbol.Spec => {
  const X = n(k * Math.max(-meter.x0, meter.x1));
  const Y = n(k * Math.max(-meter.y0, meter.y1));
  const shapes =
    k === 1
      ? meter.shapes
      : Sketch.group(` transform="scale(${n(k * 1e4) / 1e4})"`, meter.shapes);
  const laid = Sketch.layout({
    shapes,
    x0: -X,
    x1: X,
    y0: -Y,
    y1: Y,
    handles: meter.handles.map(([key, side, [x, y]]): Sketch.Handle => [
      key,
      side,
      [k * x, k * y],
    ]),
  });
  const dims = { width: 2 * X, height: 2 * Y };
  const mover: Mover | undefined =
    meter.mover == null
      ? undefined
      : {
          ...meter.mover,
          travel: [k * meter.mover.travel[0], k * meter.mover.travel[1]],
        };
  return Sketch.createBuiltin(laid, {
    padding: Sketch.paddingOf(meter, k),
    states: STATES,
    interactions: [],
    ...looksOf(meter.shapes, dims, mover),
  });
};

/**
 * sized returns a meter of a kind that draws for the width of its pipe, centered in a
 * frame of dimensions. On a pipe wider than the default it grows with the pipe, and its
 * pipe walls meet the walls of its pipe at any width and scale while its body holds
 * them.
 */
export const sized = (
  name: KindName,
  dimensions: dimensions.Dimensions,
): Custom.Sized => {
  const kind: Kind = KINDS[name];
  const drawn = new Map<string, schematic.symbol.Spec>();
  return {
    frame: { dimensions },
    draw: (tubes, scale = 1) => {
      const upright = name === "rotameter";
      const inlet = tubes?.get("1") ?? (upright ? tubes?.get("4") : undefined);
      const outlet = tubes?.get("2") ?? (upright ? tubes?.get("3") : undefined);
      const widths: Pipe["widths"] = [
        inlet ?? outlet ?? Tube.DEFAULT_WIDTH,
        outlet ?? inlet ?? Tube.DEFAULT_WIDTH,
      ];
      const k = Math.max(1, Math.max(...widths) / Tube.DEFAULT_WIDTH);
      const px = k * Primitive.resolveScale(scale);
      const key = `${widths[0]} ${widths[1]} ${px}`;
      let spec = drawn.get(key);
      if (spec == null) {
        const half = (w: number): number => n((w - WALL) / (2 * px));
        const meter = kind.draw({
          widths,
          half: [half(widths[0]), half(widths[1])],
          room: kind.room,
          px,
          lap: n(LAP / px),
        });
        const reach = Math.max(...widths) / (2 * px);
        if (upright) {
          meter.x0 = Math.min(meter.x0, -reach);
          meter.x1 = Math.max(meter.x1, reach);
        } else {
          meter.y0 = Math.min(meter.y0, -reach);
          meter.y1 = Math.max(meter.y1, reach);
        }
        spec = layout(meter, k);
        // A resize draws at each scale it passes, so the oldest drawings give way.
        for (const old of drawn.keys()) {
          if (drawn.size < KEPT) break;
          drawn.delete(old);
        }
        drawn.set(key, spec);
      }
      return spec;
    },
  };
};
