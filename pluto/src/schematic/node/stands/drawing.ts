// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = Sketch.Point;

const { WALL } = Tube;
/** LIQUID and GAS are how strongly a liquid and a gas tint what holds them. */
const LIQUID = 0.3;
const GAS = 0.1;
/** HOT is how strongly burning gas tints a chamber. */
const HOT = 0.22;
/** ACTIVE_FILL is how strongly a casing that is its pipe fills while its machine runs,
 * and a quick disconnect while it is mated, as a running pump and an open valve do. */
const ACTIVE_FILL = 0.4;
/** GRAIN is how strongly a motor's propellant grain fills in its color. */
const GRAIN = 0.45;

/** FLAME is the gray of burning gas, and of the walls that hold it. */
const FLAME = "var(--pluto-gray-l9)";
/** GLOW is the light gray of burning gas where it is brightest. */
const GLOW = "var(--pluto-gray-l10)";
/** SHAFT is the gray of a shaft or a rod, with a lighter line along its lit edge. */
const SHAFT = { fill: "var(--pluto-gray-l8)", lit: "var(--pluto-gray-l10)" };

/** WALL_CLASS marks the walls and marks in the node's color. */
const WALL_CLASS = "pluto-stand__wall";
/** CASING marks the walls of a machine whose casing is its pipe. They take the color
 * of its state, as a pump's do. */
const CASING = "pluto-stand__casing";
/** FILL marks the inside of a casing that fills while its machine runs. */
const FILL = "pluto-stand__fill";
/** REST marks the medium in a casing. It takes the color of the casing's walls. */
const REST = "pluto-stand__rest";
/** ROTOR marks the part of a machine that moves, which is lit while it runs. */
const ROTOR = "pluto-stand__rotor";
/** HEATER marks a heater, which is lit while its machine runs. */
const HEATER = "pluto-stand__heater";
/** FIRE marks burning gas, a spark, and a flame, which show only while on. */
const FIRE = "pluto-stand__fire";
/** MATED and DEMATED mark the two halves of a quick disconnect in each state. */
const MATED = "pluto-stand__mated";
const DEMATED = "pluto-stand__demated";
/** ROD marks the piston, rod, and rod eye of an actuator, which move together. */
const ROD = "pluto-stand__rod";

const { round: n, dot, polyline, xy, part, front: F } = Sketch;
const rad = (deg: number): number => (deg * Math.PI) / 180;

/** box is a rectangle with its top left at (x, y), with corners of radius r. */
const box = (x: number, y: number, w: number, h: number, r: number = 0): string =>
  Sketch.rounded(x + w / 2, y + h / 2, w, h, Math.min(r, w / 2, h / 2));

/** capsule is a rectangle whose short sides end in elliptical domes dome deep. */
const capsule = (
  cx: number,
  cy: number,
  w: number,
  h: number,
  dome: number,
): string => {
  const [x0, y0] = [cx - w / 2, cy - h / 2];
  if (w >= h) {
    const [rx, ry] = [Math.min(dome, w / 2), h / 2];
    return (
      `M${n(x0 + rx)} ${n(y0)}H${n(x0 + w - rx)}A${n(rx)} ${n(ry)} 0 0 1 ` +
      `${n(x0 + w - rx)} ${n(y0 + h)}H${n(x0 + rx)}A${n(rx)} ${n(ry)} 0 0 1 ` +
      `${n(x0 + rx)} ${n(y0)}Z`
    );
  }
  const [rx, ry] = [w / 2, Math.min(dome, h / 2)];
  return (
    `M${n(x0)} ${n(y0 + ry)}A${n(rx)} ${n(ry)} 0 0 1 ${n(x0 + w)} ${n(y0 + ry)}` +
    `V${n(y0 + h - ry)}A${n(rx)} ${n(ry)} 0 0 1 ${n(x0)} ${n(y0 + h - ry)}Z`
  );
};

/** wall strokes d in the node's color, at the width of a pipe's wall. */
const wall = (d: string, w: number = WALL, opacity: number = 1): string =>
  Sketch.stroke(d, Sketch.COLOR, w, {
    cap: "butt",
    className: WALL_CLASS,
    extra: opacity < 1 ? ` opacity="${opacity}"` : "",
  });

/** tint fills d with the ground, then with the node's color at opacity, as a medium
 * fills what holds it. className marks the medium. */
const tint = (d: string, opacity: number, className: string = Custom.SOLID): string =>
  Sketch.fill(d, Sketch.GROUND) +
  Sketch.fill(d, Sketch.COLOR, className, ` fill-opacity="${opacity}"`);

/** casingFill paints the inside d of a casing that is its pipe with the medium, and
 * fills it over that while its machine runs. */
const casingFill = (d: string): string =>
  `${tint(d, Flow.TINT.rest, `${Custom.SOLID} ${REST}`)}<path class="${FILL}" ` +
  `d="${d}" fill-opacity="${Sketch.overTint(ACTIVE_FILL)}" stroke="none" />`;

/** burning fills d with the gray of burning gas, while it burns. */
const burning = (d: string, opacity: number = HOT): string =>
  Sketch.fill(d, FLAME, FIRE, ` fill-opacity="${opacity}"`);

/** B paints shapes in the steel behind. */
const B = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.BACK, ...shapes);

/** shaft draws a shaft of radius r from x0 to x1 along the axis. */
const shaft = (x0: number, x1: number, r: number = 3.5): string =>
  Sketch.fill(box(x0, -r, x1 - x0, 2 * r, 0.5), SHAFT.fill) +
  Sketch.stroke(`M${n(x0 + 0.5)} ${n(-r + 0.8)}H${n(x1 - 0.5)}`, SHAFT.lit, 0.8);

/** Chamber sets a combustion chamber in pixels: its injector head's length and radius,
 * the chamber's radius and length, the convergent, the throat, the bell and its exit
 * radius, the cooling jacket, where the fuel manifold sits past the throat, and its
 * half width. */
interface Chamber {
  head: number;
  headR: number;
  rc: number;
  lc: number;
  conv: number;
  rt: number;
  bell: number;
  re: number;
  jacket: number;
  manifold: number;
  lobe: number;
}

/**
 * ENGINE is a thrust chamber with a contraction ratio of 4.7 and an expansion ratio of
 * 12, as on a small regenerative engine. On a 10 px line, the chamber is about 290 mm
 * across.
 */
const ENGINE: Chamber = {
  head: 10,
  headR: 20,
  rc: 13,
  lc: 40,
  conv: 16,
  rt: 6,
  bell: 52,
  re: 21,
  jacket: 6,
  manifold: 12,
  lobe: 11,
};

/** GENERATOR is a gas generator: a short chamber that narrows into its outlet pipe. */
const GENERATOR: Chamber = {
  head: 16,
  headR: 16,
  rc: 11,
  lc: 46,
  conv: 12,
  rt: Tube.DEFAULT_WIDTH / 2 - WALL / 2,
  bell: 0,
  re: 0,
  jacket: 0,
  manifold: 0,
  lobe: 0,
};

/** bez is the point at t on the quadratic curve from a through b to c. */
const bez = (a: Point, b: Point, c: Point, t: number): Point => [
  (1 - t) ** 2 * a[0] + 2 * (1 - t) * t * b[0] + t * t * c[0],
  (1 - t) ** 2 * a[1] + 2 * (1 - t) * t * b[1] + t * t * c[1],
];

/**
 * profile returns a chamber's inner wall as [x, r] from the injector face: the barrel,
 * a smooth convergent, an arc past the throat, and a bell that leaves at 30° and exits
 * at 8°. With no bell it ends at the throat.
 */
const profile = (g: Chamber): Point[] => {
  const throat = g.lc + g.conv;
  const out: Point[] = [];
  for (let x = 0; x < g.lc; x += 4) out.push([x, g.rc]);
  for (let x = g.lc; x <= throat; x += 2)
    out.push([
      x,
      g.rt + ((g.rc - g.rt) * (1 + Math.cos((Math.PI * (x - g.lc)) / g.conv))) / 2,
    ]);
  if (g.bell === 0) return out;
  const r = g.rt * 0.8;
  for (let a = 6; a <= 30; a += 6)
    out.push([throat + r * Math.sin(rad(a)), g.rt + r * (1 - Math.cos(rad(a)))]);
  const nozzle = out[out.length - 1];
  const exit: Point = [throat + g.bell, g.re];
  const [tn, te] = [Math.tan(Math.PI / 6), Math.tan(rad(8))];
  const qx = (exit[1] - nozzle[1] - te * exit[0] + tn * nozzle[0]) / (tn - te);
  const q: Point = [qx, nozzle[1] + tn * (qx - nozzle[0])];
  for (let i = 1; i <= 16; i++) out.push(bez(nozzle, q, exit, i / 16));
  return out;
};

/** radius returns the radius of the wall at x. */
const radius = (w: Point[], x: number): number => {
  const i = w.findIndex(([px]) => px >= x);
  if (i <= 0) return w[Math.max(0, i)][1];
  const [[x0, r0], [x1, r1]] = [w[i - 1], w[i]];
  return r0 + ((r1 - r0) * (x - x0)) / (x1 - x0);
};

/** offset moves the wall out by d along its normal, up to x = until. */
const offset = (w: Point[], d: number, until: number): Point[] =>
  w
    .filter(([x]) => x <= until)
    .map(([x, r], i, list) => {
      const [a, b] = [list[Math.max(0, i - 1)], list[Math.min(list.length - 1, i + 1)]];
      const slope = (b[1] - a[1]) / (b[0] - a[0] || 1);
      const s = Math.hypot(1, slope);
      return [x - (d * slope) / s, r + d / s];
    });

/** side draws the wall on the side k of the axis, from the head. */
const side = (list: Point[], k: number): string =>
  polyline(list.map(([x, r]) => [x, k * r]));

/** back draws the wall on the side k of the axis, back to the head. */
const back = (list: Point[], k: number): string =>
  list
    .toReversed()
    .map(([x, r]) => `L${xy([x, k * r])}`)
    .join("");

interface HeadOptions {
  oxSize?: number;
  /** fuelTop opens a fuel port on top of the head at this x. */
  fuelTop?: number;
  fuelSize?: number;
  /** closed closes the face of a head with no chamber. */
  closed?: boolean;
}

/**
 * head draws an injector head against its face at x = 0: a fuel manifold around an
 * oxidizer dome whose line enters on the axis. Both propellants take the node's color.
 */
const head = (
  g: Chamber,
  {
    oxSize = Tube.DEFAULT_WIDTH,
    fuelTop,
    fuelSize = Tube.DEFAULT_WIDTH,
    closed = false,
  }: HeadOptions,
): string => {
  const { head: h, headR: R, rc } = g;
  const t = g.jacket;
  const end = (oxSize - WALL) / 2;
  const neck = Math.min(end, R - 4 - Sketch.FILLET);
  const cav = Math.max(neck + 1, Math.round(rc * 0.66));
  const x = -h - Sketch.FILLET;
  const split = -h - Sketch.FILLET / 2;
  const port = (fuelSize - WALL) / 2;
  const corner =
    fuelTop == null ? 4 : Math.min(4, Math.max(1, (fuelTop + h - port) * 0.6));
  const start = n(-h + corner);
  const upper =
    `M${x} ${n(-end)}H${split}Q${-h} ${n(-end)} ${-h} ${n(-neck - Sketch.FILLET)}` +
    `V${n(-R + corner)}Q${-h} ${-R} ${start} ${-R}`;
  let top = "H0";
  let fillTop = top;
  if (fuelTop != null) {
    const left = n(fuelTop - port);
    const right = n(fuelTop + port);
    const a = Math.max(start, left - 2);
    const b = Math.min(0, right + 2);
    const before = `H${n(a)}C${left} ${-R} ${left} ${-R - 1} ${left} ${-R - 2}`;
    const after = `C${right} ${-R - 1} ${right} ${-R} ${n(b)} ${-R}H0`;
    top = `${before}M${right} ${-R - 2}${after}`;
    fillTop = `${before}H${right}${after}`;
  }
  const lower =
    `H${-h + 4}Q${-h} ${R} ${-h} ${R - 4}V${n(neck + Sketch.FILLET)}` +
    `Q${-h} ${n(end)} ${split} ${n(end)}H${x}`;
  const outline = `${upper + fillTop}V${R}${lower}Z`;
  const face = closed ? `V${R}` : `V${-rc - t}H1M1 ${rc + t}H0V${R}`;
  const divider = (k: number): string =>
    `M${split} ${n(k * end)}C${-h + 1} ${n(k * end)} ${-h + 2} ${n(k * cav)} ${-h + 5} ${n(k * cav)}H0`;
  return (
    tint(outline, LIQUID) +
    Sketch.stroke(
      upper + top + face + lower + divider(-1) + divider(1),
      Sketch.COLOR,
      WALL,
      { className: WALL_CLASS, cap: "butt" },
    ) +
    (closed ? "" : Sketch.stroke(`M1 ${-rc}H0V${rc}H1`, FLAME, WALL, { cap: "butt" }))
  );
};

/** PLUME is how far the exhaust reaches past the exit of a thrust chamber. */
const PLUME = 110;

/** FADE is how strongly each quarter of a plume fills, from the exit out. */
const FADE = [0.3, 0.2, 0.12, 0.05];

/**
 * plume draws the exhaust past an exit at x0 of radius r: a glow that fades over its
 * length in four steps, and shock diamonds on the axis. It shows while the engine
 * fires.
 */
const plume = (x0: number, r: number, length: number): string => {
  const spread = r * 0.6;
  const reach = (t: number): Point =>
    [
      [x0, r],
      [x0 + length * 0.35, r + spread * 0.7],
      [x0 + length * 0.7, r + spread],
      [x0 + length, r + spread],
    ].reduce<Point>(
      (acc, p, i) => {
        const w = [(1 - t) ** 3, 3 * (1 - t) ** 2 * t, 3 * (1 - t) * t * t, t ** 3][i];
        return [acc[0] + w * p[0], acc[1] + w * p[1]];
      },
      [0, 0],
    );
  const edge = Array.from({ length: 33 }, (_, i) => reach(i / 32));
  const at = (x: number): number => {
    const i = edge.findIndex(([px]) => px >= x);
    if (i <= 0) return edge[Math.max(0, i)][1];
    const [[xa, ya], [xb, yb]] = [edge[i - 1], edge[i]];
    return ya + ((yb - ya) * (x - xa)) / (xb - xa);
  };
  const steps = FADE.map((opacity, k) => {
    const [a, b] = [x0 + (length * k) / 4, x0 + (length * (k + 1)) / 4];
    const xs = [a, ...edge.map(([x]) => x).filter((x) => x > a && x < b), b];
    const upper: Point[] = xs.map((x) => [x, -at(x)]);
    const lower: Point[] = xs.toReversed().map((x) => [x, at(x)]);
    return Sketch.fill(
      `${polyline([...upper, ...lower])}Z`,
      FLAME,
      undefined,
      ` fill-opacity="${opacity}"`,
    );
  }).join("");
  const [sx, sy] = [length / 160, r / 40];
  const diamond = ([a, b, h]: number[]): string =>
    `M${n(x0 + a * sx)} 0L${n(x0 + ((a + b) / 2) * sx)} ${n(-h * sy)}` +
    `L${n(x0 + b * sx)} 0L${n(x0 + ((a + b) / 2) * sx)} ${n(h * sy)}Z`;
  const near = [
    [8, 52, 15],
    [56, 96, 12],
  ];
  const far = [
    [100, 132, 9],
    [136, 160, 6],
  ];
  return Sketch.group(
    ` class="${FIRE}"`,
    steps +
      Sketch.fill(near.map(diamond).join(""), GLOW, undefined, ' fill-opacity="0.24"') +
      Sketch.fill(far.map(diamond).join(""), GLOW, undefined, ' fill-opacity="0.1"'),
  );
};

/**
 * thrust draws a regeneratively cooled thrust chamber firing along +x: the injector
 * head, the chamber, the throat, and the bell. Fuel enters a manifold past the throat,
 * through a port on each side, and cools the walls on its way to the head. One port
 * feeds the whole manifold, so once a pipe holds either port, the other one closes when
 * it holds none. The plume and the burning gas show while it fires.
 */
const thrust = (
  width: Sketch.Width,
  _: number,
  tubes?: Custom.Tubes,
): Sketch.Sketch => {
  const g = ENGINE;
  const w = profile(g);
  const throat = g.lc + g.conv;
  const exit = throat + g.bell;
  const M = throat + g.manifold;
  const t = g.jacket;
  const keyOf = (k: number): string => (k < 0 ? "3" : "4");
  const pipe = (k: number) => (width(keyOf(k)) - WALL) / 2;
  const spare = (k: number): boolean =>
    tubes != null && tubes.has(keyOf(-k)) && !tubes.has(keyOf(k));
  const jout = offset(w, t, M);
  const top = jout[jout.length - 1][1] + 5;
  const [m0, m1] = [M - g.lobe, M + g.lobe];
  const shown = jout.filter(([x]) => x <= m0);
  const r1 = radius(w, m1);
  const edge = (k: number, closed: boolean): string => {
    const outer = pipe(k);
    const inner = Math.min(outer, g.lobe - 3 - Sketch.FILLET);
    const y = n(k * top);
    const end = n(k * (top + Sketch.FILLET));
    const reach = n(k * (top + 1));
    const sidePath = side(shown, k);
    const corner = n(k * (top - 3));
    const bottom = closed ? "0H0Z" : n(k * r1);
    const left = n(M - outer);
    const right = n(M + outer);
    const shoulder = n(k * radius(jout, m0));
    if (spare(k))
      return (
        `${sidePath}L${m0} ${shoulder}V${corner}Q${m0} ${y} ${m0 + 3} ${y}` +
        `H${m1 - 3}Q${m1} ${y} ${m1} ${corner}V${bottom}`
      );
    return (
      `${sidePath}L${m0} ${shoulder}V${corner}Q${m0} ${y} ${m0 + 3} ${y}` +
      `H${n(M - inner - Sketch.FILLET)}C${n(M - inner)} ${y} ${left} ${reach} ${left} ${end}` +
      `${closed ? "L" : "M"}${right} ${end}C${right} ${reach} ${n(M + inner)} ${y} ` +
      `${n(M + inner + Sketch.FILLET)} ${y}H${m1 - 3}Q${m1} ${y} ${m1} ${corner}V${bottom}`
    );
  };
  const edges = edge(-1, false) + edge(1, false);
  const core = `${side(w, -1)}${back(w, 1)}Z`;
  const shapes =
    plume(exit - 1, g.re, PLUME) +
    tint(edge(-1, true) + edge(1, true), LIQUID) +
    Sketch.fill(core, Sketch.GROUND) +
    burning(core) +
    Sketch.stroke(side(w, -1) + side(w, 1), FLAME, WALL, { cap: "butt" }) +
    Sketch.stroke(edges, Sketch.COLOR, WALL, { className: WALL_CLASS, cap: "butt" }) +
    head(g, { oxSize: width("1") });
  const y = n(top + Sketch.FILLET + WALL / 2);
  return {
    shapes,
    x0: -g.head - Sketch.FILLET - WALL / 2,
    x1: exit + WALL / 2,
    y0: -y,
    y1: y,
    handles: [
      ["1", "left", [-g.head - Sketch.FILLET, 0]],
      ["2", "right", [exit, 0]],
      ["3", "top", [M, -top - Sketch.FILLET]],
      ["4", "bottom", [M, top + Sketch.FILLET]],
    ],
  };
};

/** streams draws a spray of streams from the points ys on the face at x = 1.5, which
 * spread to spread times their height at reach and fade on their way. */
const streams = (ys: number[], reach: number, spread: number): string => {
  const half = reach / 2;
  const line = (y: number, x0: number, x1: number): string =>
    `M${n(x0)} ${n(y * (1 + ((spread - 1) * (x0 - 1.5)) / (reach - 1.5)))}` +
    `L${n(x1)} ${n(y * (1 + ((spread - 1) * (x1 - 1.5)) / (reach - 1.5)))}`;
  const dots = (x0: number, x1: number, opacity: number): string =>
    Sketch.stroke(ys.map((y) => line(y, x0, x1)).join(""), Sketch.COLOR, 1.8, {
      className: WALL_CLASS,
      extra: ` stroke-dasharray="0.01 2.99" opacity="${opacity}"`,
    });
  return dots(1.5, half, 0.8) + dots(half, reach, 0.35);
};

/**
 * injector draws an injector alone on a cold flow stand: the head of a thrust chamber
 * with its face open to the air. Its streams leave the face, spread, and fade.
 */
const injector = (width: Sketch.Width): Sketch.Sketch => {
  const g: Chamber = { ...ENGINE, head: 20, headR: 24, rc: 15, jacket: 0 };
  const ys = [-12, -7.2, -2.4, 2.4, 7.2, 12];
  const reach = 70;
  const spread = 2.6;
  const y = 12 * spread + 0.9;
  return {
    shapes:
      head(g, {
        oxSize: width("1"),
        fuelSize: width("2"),
        fuelTop: -10,
        closed: true,
      }) +
      Sketch.fill(ys.map((v) => dot(0, v, 0.85)).join(""), Sketch.GROUND) +
      streams(ys, reach, spread),
    x0: -g.head - Sketch.FILLET - WALL / 2,
    x1: reach + 0.9,
    y0: -y,
    y1: y,
    handles: [
      ["1", "left", [-g.head - Sketch.FILLET, 0]],
      ["2", "top", [-10, -g.headR - 2]],
    ],
  };
};

/**
 * generator draws a gas generator: an injector head and a short chamber that narrows
 * into its outlet pipe. The burning gas shows while it fires.
 */
const generator = (width: Sketch.Width): Sketch.Sketch => {
  const g = GENERATOR;
  const throat = g.lc + g.conv;
  const shoulder = g.lc + g.conv / 2;
  const outlet = (width("3") - WALL) / 2;
  const upper = `M0 ${-g.rc}H${g.lc}C${shoulder} ${-g.rc} ${shoulder} ${n(-outlet)} ${throat} ${n(-outlet)}`;
  const lower = `C${shoulder} ${n(outlet)} ${shoulder} ${g.rc} ${g.lc} ${g.rc}H0`;
  const core = `${upper}V${n(outlet)}${lower}Z`;
  return {
    shapes:
      Sketch.fill(core, Sketch.GROUND) +
      burning(core) +
      Sketch.stroke(
        `${upper}h0.5M${throat + 0.5} ${n(outlet)}h-0.5${lower}`,
        FLAME,
        WALL,
        {
          cap: "butt",
        },
      ) +
      head(g, { oxSize: width("1", 6), fuelTop: -8, fuelSize: width("2", 6) }),
    x0: -g.head - Sketch.FILLET - WALL / 2,
    x1: throat + WALL / 2,
    y0: -g.headR - 2 - WALL / 2,
    y1: g.headR + WALL / 2,
    handles: [
      ["1", "left", [-g.head - Sketch.FILLET, 0]],
      ["2", "top", [-8, -g.headR - 2]],
      ["3", "right", [throat, 0]],
    ],
  };
};

/**
 * igniter draws a torch igniter: a small chamber with a spark plug at its back,
 * oxidizer and fuel ports, and the port of the torch tube that carries its flame into
 * the engine. The spark jumps the gap, and the chamber burns, while it fires. A spark,
 * hypergolic, or pyrotechnic igniter draws the same body with no propellant lines.
 */
const igniter = (width: Sketch.Width): Sketch.Sketch => {
  const [w, h] = [30, 22];
  const x0 = -w / 2;
  const { walls, outline, ports } = Sketch.open(Sketch.capsulePoints(0, 0, w, h), [
    { side: "top", at: -2, ...Sketch.fit(width("3", 6), 6, Sketch.VESSEL_FILLET) },
    { side: "bottom", at: -2, ...Sketch.fit(width("4", 6), 6, Sketch.VESSEL_FILLET) },
    { side: "right", at: 0, ...Sketch.fit(width("2", 8), 8, Sketch.VESSEL_FILLET) },
  ]);
  const [ox, fuel, torch] = ports;
  const spark = "M-7 0L-5.6 -2L-4.2 1.6L-2.8 -1.4L-1.6 0";
  const shapes =
    Sketch.fill(outline, Sketch.GROUND) +
    burning(outline) +
    Sketch.stroke(walls, FLAME, WALL, { cap: "butt" }) +
    Sketch.stroke(`M${x0 + 2} 0H-7`, Sketch.REST, 1.3) +
    Sketch.stroke("M-1.6 0H1V3", Sketch.REST, 1.1) +
    Sketch.stroke(spark, Sketch.KEY, 1.3, { className: FIRE }) +
    F(Sketch.plate(x0 - 12, -6.5, 13, 13, 1.5)) +
    Sketch.stroke(`M${x0 - 8} -6V6M${x0 - 4} -6V6`, Sketch.STEEL.edge, 1, {
      cap: "butt",
    }) +
    Sketch.fill(box(x0 - 23, -3.4, 11.5, 6.8, 2), Sketch.REST) +
    F(Sketch.plate(x0 - 28, -2, 5.5, 4, 1));
  return {
    shapes,
    x0: x0 - 28.5,
    x1: torch[0] + WALL / 2,
    y0: ox[1] - WALL / 2,
    y1: fuel[1] + WALL / 2,
    handles: [
      ["1", "left", [x0 - 28, 0]],
      ["2", "right", torch],
      ["3", "top", ox],
      ["4", "bottom", fuel],
    ],
  };
};

/** hatch draws short diagonal strokes that fill the bands from r0 to r1 above and
 * below the axis, between x0 and x1. */
const hatch = (x0: number, x1: number, r0: number, r1: number): string => {
  let d = "";
  for (const k of [-1, 1])
    for (let y = r0 + 1.6; y <= r1 - 1; y += 3.2)
      for (let x = x0 + 1.5; x < x1 - 0.9; x += 4)
        d += `M${n(x - 1.1)} ${n(k * y - 1)}L${n(x + 1.1)} ${n(k * y + 1)}`;
  return d;
};

/**
 * turbopump draws one shaft that carries an oxidizer pump, a fuel pump, and the
 * turbine that drives them, seen from the side, each housing cut away. Each pump's
 * casing is its pipe and fills while it runs, as a pump's does, and the turbine burns.
 * The impellers and the turbine's blades are lit while it runs. The fuel pump's center
 * is the origin.
 */
const turbopump = (width: Sketch.Width): Sketch.Sketch => {
  const housing = (
    cx: number,
    w: number,
    h: number,
    openings: Sketch.Opening[],
  ): Sketch.Opened =>
    Sketch.open(
      Sketch.capsulePoints(cx, 0, w, h),
      openings.map((o) => ({
        ...o,
        at: o.at + (o.side === "top" || o.side === "bottom" ? cx : 0),
      })),
    );
  const ox = housing(-46, 28, 56, [
    { side: "left", at: 0, ...Sketch.fit(width("1"), Tube.DEFAULT_WIDTH) },
    { side: "top", at: 0, ...Sketch.fit(width("2"), Tube.DEFAULT_WIDTH) },
  ]);
  const fuel = housing(0, 28, 56, [
    { side: "bottom", at: 0, ...Sketch.fit(width("3"), Tube.DEFAULT_WIDTH) },
    { side: "top", at: 0, ...Sketch.fit(width("4"), Tube.DEFAULT_WIDTH) },
  ]);
  const turbineHeight = 64;
  const turbine = housing(48, 30, turbineHeight, [
    { side: "bottom", at: 0, ...Sketch.fit(width("5"), Tube.DEFAULT_WIDTH) },
    { side: "right", at: 0, ...Sketch.fit(width("6", 14), 14) },
  ]);
  const pumps = ox.outline + fuel.outline;
  let vanes = "";
  for (let y = 19; y <= 27; y += 3.2)
    vanes += `M37.4 ${n(y + 1)}L39.6 ${n(y - 1)}M37.4 ${n(-y + 1)}L39.6 ${n(-y - 1)}`;
  const disc = (x: number, r: number): string =>
    `M${n(x)} ${n(-r + 1.2)}V${n(r - 1.2)}`;
  const shapes =
    casingFill(pumps) +
    Sketch.stroke(ox.walls + fuel.walls, Sketch.COLOR, WALL, {
      className: CASING,
      cap: "butt",
    }) +
    Sketch.fill(turbine.outline, Sketch.GROUND) +
    burning(turbine.outline) +
    Sketch.stroke(turbine.walls, FLAME, WALL, { cap: "butt" }) +
    shaft(-40, 52, 2.4) +
    F(Sketch.plate(-29, -6, 10, 12, 1.5), Sketch.plate(19, -6, 10, 12, 1.5)) +
    Sketch.stroke(
      hatch(-50, -42, 3.5, 20) + hatch(-4, 4, 3.5, 20) + hatch(42, 49, 18.5, 27),
      Sketch.REST,
      1.2,
      {
        className: ROTOR,
      },
    ) +
    Sketch.stroke(disc(-41, 21) + disc(5, 21) + disc(50, 27.5), Sketch.REST, 2.4, {
      className: ROTOR,
    }) +
    Sketch.stroke(vanes, FLAME, 1.3);
  const [oxIn, oxOut] = ox.ports;
  const [fuelIn, fuelOut] = fuel.ports;
  const [gasIn, exhaust] = turbine.ports;
  return {
    shapes,
    x0: oxIn[0] - WALL / 2,
    x1: exhaust[0] + WALL / 2,
    y0: oxOut[1] - WALL / 2,
    y1: gasIn[1] + WALL / 2,
    padding: {
      top: Math.min(0, -turbineHeight / 2 - oxOut[1]),
      bottom: 0,
      left: 0,
      right: 0,
    },
    handles: [
      ["1", "left", oxIn],
      ["2", "top", oxOut],
      ["3", "bottom", fuelIn],
      ["4", "top", fuelOut],
      ["5", "bottom", gasIn],
      ["6", "right", exhaust],
    ],
  };
};

interface MotorOptions {
  /** hybrid draws one fuel grain and an injector that sprays oxidizer into a chamber
   * ahead of it. Otherwise the motor has four cast segments and an igniter. */
  hybrid?: boolean;
}

/** MOTOR is a motor's length, its case's radius, and the reach of its plume. */
const MOTOR = { L: 140, R: 14, plume: 70 };

/**
 * motor draws a solid or hybrid rocket motor firing along +x: a steel case with its
 * closures, the grain with its port, and the nozzle. The grain takes the node's color.
 * While it fires, the port burns, its burning surface is lit, and the plume shows.
 */
const motor = ({ hybrid = false }: MotorOptions): Sketch.Sketch => {
  const { L, R } = MOTOR;
  const cw = 2.5;
  const ri = R - cw;
  const bore = hybrid ? 6 : 5.2;
  const inside = box(1, -ri, L - 2, 2 * ri);
  const noz = (k: number): string =>
    `M${L - 3} ${n(k * ri)}L${L + 8} ${n(k * 4.6)}Q${L + 11} ${n(k * 4.2)} ${L + 14} ` +
    `${n(k * 4.8)}L${L + 38} ${n(k * 12)}`;
  const nozIn =
    `M${L - 3} ${-ri}L${L + 8} -4.6Q${L + 11} -4.2 ${L + 14} -4.8L${L + 38} -12V12` +
    `L${L + 14} 4.8Q${L + 11} 4.2 ${L + 8} 4.6L${L - 3} ${ri}Z`;
  const gas = inside + nozIn;
  const segs: Point[] = hybrid
    ? [[24, L - 20]]
    : [0, 1, 2, 3].map((i) => [
        5 + i * ((L - 11) / 4) + 1,
        5 + (i + 1) * ((L - 11) / 4) - 1,
      ]);
  const grains = segs
    .map(([a, b]) => box(a, -ri, b - a, ri - bore) + box(a, bore, b - a, ri - bore))
    .join("");
  // The burning surface is the port of each grain, and the ends of each segment.
  const faces = segs
    .map(([a, b]) => {
      const port = `M${n(a)} ${-bore}H${n(b)}M${n(a)} ${bore}H${n(b)}`;
      if (hybrid) return port;
      const ends =
        `M${n(a)} ${-ri}V${-bore}M${n(b)} ${-ri}V${-bore}` +
        `M${n(a)} ${bore}V${ri}M${n(b)} ${bore}V${ri}`;
      return port + ends;
    })
    .join("");
  let shapes =
    plume(L + 37, 12, MOTOR.plume) +
    Sketch.fill(gas, Sketch.GROUND) +
    burning(gas) +
    Sketch.fill(grains, Sketch.GROUND) +
    Sketch.fill(grains, Sketch.COLOR, Custom.SOLID, ` fill-opacity="${GRAIN}"`) +
    Sketch.stroke(faces, GLOW, 1, {
      cap: "butt",
      className: FIRE,
      extra: ' opacity="0.7"',
    }) +
    Sketch.stroke(noz(-1) + noz(1), FLAME, WALL) +
    F(
      Sketch.plate(0, -R, L, cw + 0.5, 1),
      Sketch.plate(0, R - cw - 0.5, L, cw + 0.5, 1),
      Sketch.plate(-3, -R - 1, 6, 2 * R + 2, 2),
      Sketch.plate(L - 4, -R - 1, 7, 2 * R + 2, 2),
    );
  let x0 = -9;
  if (hybrid) {
    const dome = "M-3 -7H-9Q-13 -7 -13 -3V-2.25M-13 2.25V3Q-13 7 -9 7H-3";
    const domeIn = "M-3 -7H-9Q-13 -7 -13 -3V3Q-13 7 -9 7H-3Z";
    const holes = [-8, -4, 0, 4, 8];
    const spray = holes.map((y) => `M7 ${y}L${n(24)} ${n(y * 1.25)}`).join("");
    shapes +=
      tint(domeIn, LIQUID) +
      wall(dome) +
      Sketch.fill(box(3, -ri, 3.5, 2 * ri, 1), Sketch.STEEL.fill) +
      Sketch.fill(holes.map((y) => box(3, y - 0.6, 3.5, 1.2)).join(""), Sketch.GROUND) +
      Sketch.stroke(spray, Sketch.COLOR, 1.4, {
        className: `${WALL_CLASS} ${FIRE}`,
        extra: ' stroke-dasharray="0.01 2.99" opacity="0.6"',
      });
    x0 = -13;
  } else shapes += F(Sketch.plate(-9, -4.5, 6.5, 9, 1.5));
  return {
    shapes,
    x0: x0 - WALL / 2,
    x1: L + 38 + WALL / 2,
    y0: -R - 1.5,
    y1: R + 1.5,
    handles: [["1", "left", [x0, 0]]],
  };
};

/**
 * composite draws a composite overwrapped bottle: a dark overwrap of fiber around its
 * liner, with a polar boss at each end. Its line leaves the top boss.
 */
const composite = (): Sketch.Sketch => {
  const [w, h, neck] = [34, 104, 6];
  const cy = neck + h / 2;
  const body = capsule(0, cy, w, h, w / 2);
  const wrap = (k: number): string => capsule(0, cy, w + k, h + k, (w + k) / 2);
  return {
    shapes:
      Sketch.fill(wrap(5), Sketch.STEEL.fill) +
      Sketch.stroke(wrap(2.6), Sketch.STEEL.lit, 2.4, {
        cap: "butt",
        extra: ' stroke-dasharray="0.7 2.3" opacity="0.55"',
      }) +
      Sketch.stroke(wrap(5), Sketch.STEEL.edge, 1) +
      tint(body, GAS) +
      wall(body) +
      F(Sketch.plate(-4, 0, 8, neck + 2, 1), Sketch.plate(-3, neck + h + 1, 6, 4, 1)),
    x0: -(w + 5) / 2 - 0.5,
    x1: (w + 5) / 2 + 0.5,
    y0: -0.5,
    y1: neck + h + 5.5,
    handles: [["1", "top", [0, 0]]],
  };
};

/** steel draws a steel gas bottle with its cylinder valve on top. Its line leaves the
 * valve. */
const steel = (): Sketch.Sketch => {
  const [w, h, neck] = [20, 110, 10];
  const body = capsule(0, neck + h / 2, w, h, w / 2);
  const inset = 7.5 - (w + WALL) / 2;
  return {
    shapes:
      tint(body, GAS) +
      wall(body) +
      F(Sketch.plate(-4.5, 0, 9, neck + 1, 1.2), Sketch.plate(4.5, 2, 2.5, 6, 0.8)) +
      F(Sketch.plate(-7, neck - 1, 14, 2.5, 1)),
    x0: -7.5,
    x1: 7.5,
    padding: { top: 0, bottom: 0, left: inset, right: inset },
    y0: -0.5,
    y1: neck + h + WALL / 2,
    handles: [["1", "top", [0, 0]]],
  };
};

/** STACK is a stack's height from its base, its pipe's outer width, and where its inlet
 * tees in above the base. */
const STACK = { height: 300, size: 14, tee: 34 };

interface StackOptions {
  /** flare draws a flare with a tip and a pilot, and a flame while it is lit. */
  flare?: boolean;
  height?: number;
  inletRadius?: number;
}

/**
 * stack draws a vent or flare stack: a tall pipe on a base, with its inlet teed in from
 * the side over a drain leg. A vent ends open. A flare ends in a tip with a pilot, and
 * a flame stands on the tip while it is lit. The base is the origin.
 */
const stack = (
  { flare = false, height = STACK.height, inletRadius }: StackOptions,
  width: Sketch.Width,
): Sketch.Sketch => {
  const { size, tee } = STACK;
  const a = size / 2 - WALL / 2;
  const top = -height;
  // A vent's inlet tees in from the left, a flare's from the right, where its pilot
  // line runs.
  const k = flare ? 1 : -1;
  const p = (width("1") - WALL) / 2;
  const inlet = -tee;
  // At small scales the pipe can reach the foot. Extend the drain leg below it.
  const foot = Math.max(-8, inlet + (inletRadius ?? p + WALL / 2) + Sketch.FILLET);
  const y0 = foot + 2;
  const end = flare ? top + 3 : top;
  // The wall on the inlet's side opens for the inlet's pipe, through fillets.
  const opened =
    `M${n(k * a)} ${y0}V${n(inlet + p + Sketch.FILLET)}Q${n(k * a)} ${n(inlet + p)} ` +
    `${n(k * (a + Sketch.FILLET))} ${n(inlet + p)}` +
    `M${n(k * (a + Sketch.FILLET))} ${n(inlet - p)}` +
    `Q${n(k * a)} ${n(inlet - p)} ${n(k * a)} ${n(inlet - p - Sketch.FILLET)}` +
    `V${n(end)}`;
  // The inlet's mouth fills to where its pipe meets the stack.
  const mouth = box(
    Math.min(k * a, k * (a + Sketch.FILLET)),
    inlet - p,
    Sketch.FILLET,
    2 * p,
  );
  const tube = box(-a, end, 2 * a, y0 - end) + mouth;
  let shapes =
    tint(tube, GAS) +
    wall(`M${n(-k * a)} ${y0}V${n(end)}${opened}`) +
    F(Sketch.plate(-13, foot, 26, 6, 1.5)) +
    B(Sketch.plate(-26, foot + 6, 52, 9, 1.5));
  const ports: Sketch.Handle[] = [
    ["1", flare ? "right" : "left", [k * (a + Sketch.FILLET), inlet]],
  ];
  let y = top - 0.75;
  let padding: Sketch.Sketch["padding"];
  if (flare) {
    const f0 = top - 14;
    const H = 74;
    const flame =
      `M-8 ${f0}C-17 ${f0 - 18} -12 ${f0 - 46} 0 ${f0 - H}` +
      `C12 ${f0 - 46} 17 ${f0 - 18} 8 ${f0}Z`;
    const core =
      `M-5 ${f0}C-10 ${f0 - 12} -6 ${f0 - 30} 0 ${f0 - 44}` +
      `C6 ${f0 - 30} 10 ${f0 - 12} 5 ${f0}Z`;
    const pilot =
      `M11 ${top - 8}C9 ${top - 12} 12 ${top - 17} 13 ${top - 20}` +
      `C14 ${top - 17} 17 ${top - 12} 15 ${top - 8}Z`;
    shapes +=
      Sketch.group(
        ` class="${FIRE}"`,
        Sketch.fill(flame, FLAME, undefined, ' fill-opacity="0.35"') +
          Sketch.fill(core, GLOW, undefined, ' fill-opacity="0.45"') +
          Sketch.fill(pilot, GLOW, undefined, ' fill-opacity="0.6"'),
      ) +
      F(Sketch.plate(-11, top - 14, 22, 17, 2.5)) +
      Sketch.stroke(`M-9 ${top - 9}H9`, Sketch.STEEL.edge, 1);
    ports.push(["2", "right", [11, top - 6]]);
    // The box holds the flame, so the label above a lit flare stays clear of it.
    y = f0 - H - 0.5;
    padding = { top: H, right: 0, bottom: 0, left: 0, effects: true };
  }
  return {
    shapes,
    x0: -26.5,
    x1: 26.5,
    y0: y,
    y1: foot + 15.5,
    handles: ports,
    padding,
  };
};

/** TRAVEL is how far an actuator's rod moves each way from its middle. */
const TRAVEL = 9;

/**
 * actuator draws a hydraulic linear actuator: a barrel cut away to show the oil and the
 * piston, a rod to an eye at each end, and a servo valve on top that takes the
 * command. The piston, rod, and rod eye move together with the actuator's position.
 * The cap end's eye is the origin.
 */
const actuator = (): Sketch.Sketch => {
  const [x0, x1, r] = [14, 84, 11];
  const bore = box(x0, -r, x1 - x0, 2 * r);
  const eye = (x: number): string =>
    F(Sketch.plate(x - 7, -7, 14, 14, 7)) + Sketch.fill(dot(x, 0, 2.8), Sketch.GROUND);
  const rod = Sketch.group(
    ` class="${ROD}"`,
    shaft(50, 140, 4) +
      F(
        Sketch.plate(42, -r + WALL, 8, 2 * r - 2 * WALL, 1),
        Sketch.plate(137, -5.5, 6, 11, 1),
      ) +
      Sketch.stroke(
        `M43.6 ${-r + 2}V${r - 2}M48.4 ${-r + 2}V${r - 2}`,
        Sketch.STEEL.edge,
        1,
        {
          cap: "butt",
        },
      ) +
      eye(148),
  );
  return {
    shapes:
      F(Sketch.plate(-15, -15, 5, 30, 1.5), Sketch.plate(-11, -4, 8, 8, 1)) +
      eye(0) +
      F(Sketch.plate(5, -5, 10, 10, 1)) +
      tint(bore, LIQUID) +
      rod +
      wall(`M${x0} ${-r}H${x1}M${x0} ${r}H${x1}`) +
      F(
        Sketch.plate(x0 - 4, -r - 2, 6, 2 * r + 4, 1.5),
        Sketch.plate(x1 - 2, -r - 2, 9, 2 * r + 4, 1.5),
        Sketch.plate(30, -r - 13, 36, 12, 1.5),
        Sketch.plate(41, -r - 21, 14, 8.5, 3),
        Sketch.plate(45.5, -r - 25, 5, 4.5, 1),
      ),
    x0: -15.5,
    x1: 155 + TRAVEL + 0.5,
    y0: -r - 25.5,
    y1: 15.5,
    handles: [
      ["1", "top", [35, -r - 13]],
      ["2", "top", [61, -r - 13]],
      ["3", "top", [48, -r - 25]],
    ],
  };
};

/** blade is one blade of a fan seen from its side, centered at (x, y). */
const blade = (x: number, y: number, flip: boolean, l: number, rise: number): string =>
  `M${n(x - l)} ${n(y + (flip ? -rise : rise))}` +
  `L${n(x + l)} ${n(y + (flip ? rise : -rise))}`;

/**
 * blades draws the three blades of a fan seen from its side, at rest: one in front
 * and two behind, which draw fainter. The fan turns about (cx, cy), r out, along x, or
 * along y when upright.
 */
const blades = (
  cx: number,
  cy: number,
  r: number,
  { l = 5, rise = 1.4, w = 2.6, upright = false } = {},
): string => {
  const place = (u: number, flip: boolean): string => {
    if (!upright) return blade(cx + u, cy, flip, l, rise);
    const [ax, ay] = [-rise * (flip ? -1 : 1), l];
    return `M${n(cx - ax)} ${n(cy + u - ay)}L${n(cx + ax)} ${n(cy + u + ay)}`;
  };
  const front = place(-r / 2, false);
  const behind = place(r, true) + place(-r / 2, true);
  return (
    Sketch.stroke(behind, Sketch.REST, w, {
      className: ROTOR,
      extra: ' opacity="0.65"',
    }) + Sketch.stroke(front, Sketch.REST, w, { className: ROTOR })
  );
};

/** heater draws a resistive heater on its lead, lit while its machine runs. */
const heater = (x: number, y: number): string =>
  Sketch.stroke(
    `M${x} ${y - 16}v4l4.5 2.5l-9 4.5l9 4.5l-9 4.5l9 4.5l-4.5 2.5v4`,
    Sketch.REST,
    1.3,
    {
      className: HEATER,
    },
  );

/**
 * climate draws an environmental test chamber in section: an insulated cabinet over its
 * machine bay. The workspace holds a test item on a shelf, with its cable out through a
 * gland in the left wall. Behind a perforated baffle, the plenum holds the fan, the
 * heater, the cooling coil, and the LN2 boost nozzle, fed through the right wall. The
 * cabinet's top left is the origin.
 */
const climate = (): Sketch.Sketch => {
  const [W, H] = [150, 184];
  const [ix0, iy0, ix1, iy1] = [10, 10, W - 10, 138];
  const room = box(ix0, iy0, ix1 - ix0, iy1 - iy0, 3);
  const bx = W - 46;
  const px = (bx + ix1) / 2;
  const fanY = iy0 + 20;
  const slot = Sketch.rounded(px, fanY, 32, 6, 1);
  const [nx, ny] = [ix1 - 4, 92];
  const ln2 = 6 / 2 - WALL / 2;
  const feed = box(nx, ny - ln2, W - nx, 2 * ln2);
  const gland =
    F(
      Sketch.plate(10, 88 - 7.5, 2.6, 15, 0.6),
      {
        d:
          `M-6 ${88 - 6.5}L-11 ${88 - 4}Q-12 ${88 - 3.7} -12 ${88 - 2.5}` +
          `V${88 + 2.5}Q-12 ${88 + 3.7} -11 ${88 + 4}L-6 ${88 + 6.5}Z`,
      },
      Sketch.plate(-6, 88 - 7.5, 6, 15, 1),
    ) + Sketch.stroke(`M-1 ${88 - 2.5}H-5M-1 ${88 + 2.5}H-5`, Sketch.STEEL.edge, 1);
  return {
    shapes:
      F(Sketch.plate(0, 0, W, H, 4)) +
      tint(room, GAS) +
      wall(room) +
      Sketch.stroke(
        [0, 1, 2, 3, 4].map((i) => `M14 ${152 + i * 6}H${W - 14}`).join(""),
        Sketch.BACK.fill,
        2.5,
        { cap: "butt" },
      ) +
      Sketch.stroke(`M${bx} ${iy0 + 14}V${iy1 - 14}`, Sketch.STEEL.lit, 1.5, {
        cap: "butt",
        extra: ' stroke-dasharray="3 2.4"',
      }) +
      F(
        Sketch.plate(ix0 + 2, 104, bx - ix0 - 8, 3.5, 1),
        Sketch.plate(ix0 + 18, 70, 48, 34, 3),
        Sketch.plate(ix0 + 26, 64, 7, 6, 1),
        Sketch.plate(ix0 + 51, 64, 7, 6, 1),
      ) +
      Sketch.stroke(`M${ix0 + 18} 88H0`, Sketch.REST, 1.5) +
      Sketch.fill(slot, Sketch.GROUND) +
      blades(px, fanY, 10) +
      Sketch.stroke(slot, Sketch.STEEL.edge, 1) +
      F(
        Sketch.plate(px - 1.2, fanY + 3, 2.4, 4),
        Sketch.plate(px - 5, fanY + 7, 10, 8, 1.5),
      ) +
      heater(px, 60) +
      F(Sketch.plate(px - 12, 108, 24, 20, 2)) +
      Sketch.stroke(
        [0, 1, 2, 3].map((i) => `M${px - 10} ${112 + i * 4}H${px + 10}`).join(""),
        Sketch.STEEL.lit,
        0.9,
        { extra: ' opacity="0.7"' },
      ) +
      tint(feed, Flow.TINT.rest) +
      wall(`M${nx + 2} ${n(ny - ln2)}H${W}M${nx + 2} ${n(ny + ln2)}H${W}`) +
      Sketch.fill(
        `M${nx + 4} ${ny - 3}H${nx - 2}L${nx - 5} ${ny}L${nx - 2} ${ny + 3}H${nx + 4}Z`,
        Sketch.COLOR,
        Custom.SOLID,
      ) +
      gland,
    x0: -12.5,
    x1: W + 0.5,
    y0: -0.5,
    y1: H + 0.5,
    handles: [
      ["1", "left", [-12, 88]],
      ["2", "right", [W, ny]],
    ],
  };
};

/**
 * impeller draws a small impeller seen from its side, at rest: a blade to each side, a
 * blade toward the viewer, and the hub. It is lit while its machine runs.
 */
const impeller = (x: number, y: number): string =>
  Sketch.stroke(
    `M${x + 2} ${y}H${x + 7.5}M${x - 7.5} ${y}H${x - 2}`,
    Sketch.REST,
    2.9,
    {
      cap: "butt",
      className: ROTOR,
    },
  ) +
  Sketch.stroke(`M${x - 1.7} ${y - 1.45}L${x + 1.7} ${y + 1.45}`, Sketch.REST, 1.4, {
    className: ROTOR,
  }) +
  Sketch.stroke(`M${x} ${y - 1.2}V${y + 1.2}`, Sketch.REST, 3.6, { className: ROTOR });

/**
 * bath draws a refrigerated and heated circulating bath: an open tank of bath fluid in
 * a steel housing, with the control head on a bridge. Under the head, the pump's
 * impeller turns in the fluid beside the heater coil, and the pump sends the fluid out
 * to an external loop and takes it back. The tank's center is the origin.
 */
const bath = (): Sketch.Sketch => {
  const [w, h, r] = [112, 62, 8];
  const tank = Sketch.rounded(0, 0, w, h, r);
  const level = h / 2 - 0.74 * h;
  const inner = r - WALL / 2;
  const liquid =
    `M${-w / 2 + 0.75} ${n(level)}H${w / 2 - 0.75}V${n(h / 2 - r)}` +
    `A${inner} ${inner} 0 0 1 ${w / 2 - r} ${n(h / 2 - 0.75)}H${-w / 2 + r}` +
    `A${inner} ${inner} 0 0 1 ${-w / 2 + 0.75} ${n(h / 2 - r)}Z`;
  const top = -h / 2;
  const hx = 8;
  return {
    shapes:
      F(
        Sketch.plate(-66, -38, 132, 82, 4),
        Sketch.plate(-50, 44, 8, 4, 1),
        Sketch.plate(42, 44, 8, 4, 1),
      ) +
      Sketch.fill(tank, Sketch.GROUND) +
      Sketch.fill(liquid, Sketch.COLOR, Custom.SOLID, ` fill-opacity="${LIQUID}"`) +
      wall(`M${-w / 2 + 1.5} ${n(level)}H${w / 2 - 1.5}`) +
      wall(tank) +
      F(
        Sketch.plate(-58, top - 4, 116, 5, 1.5),
        Sketch.plate(hx + 20, top, 8, 40, 1.5),
      ) +
      impeller(hx + 24, top + 44) +
      heater(hx + 42, top + 30) +
      Sketch.stroke(`M${hx + 42} ${top + 14}V${top + 1}`, Sketch.REST, 1.3) +
      F(
        Sketch.plate(hx, top - 26, 56, 24, 3),
        Sketch.plate(hx + 56, top - 20, 6, 6, 1),
        Sketch.plate(hx + 56, top - 10, 6, 6, 1),
      ) +
      F(Sketch.plate(hx + 6, top - 21, 22, 11, 2)) +
      Sketch.fill(box(hx + 8, top - 19, 18, 7, 1.5), Sketch.GROUND) +
      wall(`M${hx + 11} ${top - 15.5}H${hx + 23}`, 1.4),
    x0: -66.5,
    x1: hx + 62.5,
    y0: top - 26.5,
    y1: 48.5,
    handles: [
      ["1", "right", [hx + 62, top - 17]],
      ["2", "right", [hx + 62, top - 7]],
    ],
  };
};

/**
 * chiller draws an air cooled process chiller: a steel cabinet with a condenser fan on
 * top, louvers, and a display, cut away to show the evaporator. The process fluid
 * leaves cold at the evaporator's head and returns warm at its foot, through the right
 * side. The cabinet's top left is the origin.
 */
const chiller = (width: Sketch.Width): Sketch.Sketch => {
  const [W, H] = [150, 110];
  const win = box(84, 12, 56, 88, 3);
  const [cx, cy] = [112, 56];
  const evap = Sketch.open(Sketch.boxPoints(cx, cy, 26, 66, 8), [
    {
      side: "right",
      at: cy - 20,
      ...Sketch.fit(width("1"), Tube.DEFAULT_WIDTH, Sketch.VESSEL_FILLET),
      reach: W - cx - 13,
    },
    {
      side: "right",
      at: cy + 20,
      ...Sketch.fit(width("2"), Tube.DEFAULT_WIDTH, Sketch.VESSEL_FILLET),
      reach: W - cx - 13,
    },
  ]);
  const slot = Sketch.rounded(70, -7, 76, 8, 1);
  const [supply, back] = evap.ports;
  return {
    shapes:
      F(
        Sketch.plate(0, 0, W, H, 3),
        Sketch.plate(4, H, 10, 4, 1),
        Sketch.plate(W - 14, H, 10, 4, 1),
      ) +
      Sketch.fill(win, Sketch.GROUND) +
      Sketch.stroke(win, Sketch.STEEL.edge, 1) +
      Sketch.stroke(
        [0, 1, 2, 3, 4, 5].map((i) => `M12 ${52 + i * 7}H70`).join(""),
        Sketch.BACK.fill,
        2.5,
        { cap: "butt" },
      ) +
      F(Sketch.plate(12, 14, 30, 16, 2)) +
      Sketch.fill(box(15, 17, 24, 10, 1.5), Sketch.GROUND) +
      wall("M19 22H33", 1.4) +
      tint(evap.outline, LIQUID) +
      wall(evap.walls) +
      wall(
        [-7, -2.5, 2, 6.5].map((x) => `M${cx + x} ${cy - 24}V${cy + 24}`).join(""),
        1,
        0.55,
      ) +
      F(Sketch.plate(26, -14, 88, 14, 2)) +
      Sketch.fill(slot, Sketch.GROUND) +
      blades(70, -7, 30, { l: 6, rise: 1.6, w: 3 }) +
      Sketch.stroke(slot, Sketch.STEEL.edge, 1),
    x0: -0.5,
    x1: W + 0.5,
    y0: -14.5,
    y1: H + 4.5,
    handles: [
      ["1", "right", supply],
      ["2", "right", back],
    ],
  };
};

/**
 * coupling draws two bolted shaft hubs at x, at rest: a bolt in front and two behind.
 * The bolts are lit while the machine runs.
 */
const coupling = (x: number, r: number = 10, w: number = 8): string =>
  F(
    Sketch.plate(x - w / 2, -r, w / 2 - 0.5, 2 * r, 1.5),
    Sketch.plate(x + 0.5, -r, w / 2 - 0.5, 2 * r, 1.5),
  ) +
  Sketch.stroke(
    `M${x - 2.8} ${-r + 3}H${x + 2.8}M${x - 2.8} ${r - 3}H${x + 2.8}`,
    Sketch.REST,
    2,
    {
      className: ROTOR,
      extra: ' opacity="0.65"',
    },
  ) +
  Sketch.stroke(`M${x - 2.8} 0H${x + 2.8}`, Sketch.REST, 2, { className: ROTOR });

/**
 * machine draws an electric motor or generator from the side: a finned frame with end
 * shields, a fan cowl, a terminal box, and feet, with its shaft and a coupling half on
 * the drive end. The drive end face, on the shaft, is the origin.
 */
const machine = (): string =>
  F(Sketch.plate(-58, -14.5, 15, 29, 6)) +
  Sketch.stroke(
    [-54, -50.5, -47].map((x) => `M${x} -8V8`).join(""),
    Sketch.BACK.fill,
    1.6,
  ) +
  F(Sketch.plate(-45, -13, 6, 26, 1.5), Sketch.plate(-40, -16, 38, 32, 2)) +
  Sketch.stroke(
    [-11.5, -7.5, -3.5, 0.5, 4.5, 8.5, 12.5].map((y) => `M-37 ${y}H-5`).join(""),
    Sketch.STEEL.edge,
    1,
    { cap: "butt" },
  ) +
  F(
    Sketch.plate(-3, -13, 6, 26, 1.5),
    Sketch.plate(-30, -24.5, 17, 9, 1.5),
    Sketch.plate(-24.5, -28.5, 6, 4.5, 1),
    Sketch.plate(-37, 15, 10, 7, 1),
    Sketch.plate(-15, 15, 10, 7, 1),
  ) +
  shaft(3, 14) +
  coupling(17.5);

/** electric draws an electric machine on a short shaft. A motor takes power through its
 * terminal box, and a generator gives it. */
const electric = (): Sketch.Sketch => ({
  shapes: machine(),
  x0: -58.5,
  x1: 22,
  y0: -29,
  y1: 22.5,
  handles: [["1", "top", [-21.5, -28.5]]],
});

/**
 * dyno draws a cradled AC dynamometer: its body hangs on trunnions in two pedestals on
 * a bed, and a link from its side to a load cell on the bed measures the torque. Its
 * shaft leaves the left end through a coupling. The dynamometer's center, on the
 * shaft, is the origin.
 */
const dyno = (): Sketch.Sketch => {
  const R = 26;
  const bed = 40;
  const [l, r] = [-65, 65];
  const pedestal = (x: number): Sketch.Shape => ({
    d: `M${x - 7} -6H${x + 7}L${x + 13} ${bed}H${x - 13}Z`,
    lit: `M${x - 6} -5H${x + 6}`,
  });
  return {
    shapes:
      F(Sketch.plate(l - 19, bed, r - l + 38, 9, 2), pedestal(l), pedestal(r)) +
      shaft(-79, -61, 3.2) +
      coupling(-81) +
      F(Sketch.plate(-59, -R, 118, 2 * R, 5)) +
      Sketch.stroke(
        [-18, -10, -2, 6, 14].map((y) => `M-51 ${y}H51`).join(""),
        Sketch.STEEL.edge,
        1,
        {
          cap: "butt",
        },
      ) +
      F(Sketch.plate(-63, -21, 6, 42, 2), Sketch.plate(57, -21, 6, 42, 2)) +
      F({ d: dot(l, 0, 7) }, { d: dot(r, 0, 7) }) +
      F(
        Sketch.plate(17, -R - 16, 30, 16, 2),
        Sketch.plate(-39, -R - 9, 22, 9, 1.5),
        Sketch.plate(-31, -R - 13, 6, 4.5, 1),
        Sketch.plate(-5, R - 2, 12, 6, 1.5),
        Sketch.member(1, R + 4, 1, R + 8, 3),
        Sketch.plate(-5, R + 8, 12, 6, 2),
      ) +
      Sketch.stroke(
        [0, 1, 2, 3].map((i) => `M${22 + i * 6} ${-R - 13}V${-R - 3}`).join(""),
        Sketch.BACK.fill,
        1.6,
      ),
    x0: -85.5,
    x1: r + 19.5,
    y0: -R - 16.5,
    y1: bed + 9.5,
    handles: [["1", "top", [-28, -R - 13]]],
  };
};

/** LineKind draws a body that sits on a pipe of half width a, along x, with the pipe
 * meeting it at the origin. */
type LineKind = (a: number, px: number, tubes?: Custom.Tubes) => Sketch.Sketch;

const ends = (a: number, px: number, tubes?: Custom.Tubes) => {
  const half = (key: string) => (tubes?.get(key) ?? 2 * a * px) / (2 * px);
  const inlet = half("1");
  const outlet = half("2");
  const wall = WALL / (2 * px);
  return { inlet, outlet, leftWall: inlet - wall, rightWall: outlet - wall };
};

/**
 * disconnect draws a quick disconnect cut away, from the ground side on the left to the
 * vehicle side on the right: a coupler with a release collar and a nipple, each with a
 * poppet. Mated, the halves meet and fill, and the poppets stand open in the brightest
 * ink. Demated, the halves stand apart, each poppet seals its face, and the ground
 * shows between them.
 */
const disconnect: LineKind = (a, px, tubes) => {
  const { leftWall, rightWall } = ends(a, px, tubes);
  const w = a - WALL / (2 * px);
  const [R1, R2] = [a + 5, a + 3];
  const ph = 0.96 * a;
  const halves = (gap: number, mated: boolean): string => {
    const [l, r] = [(x: number): number => x - gap, (x: number): number => x + gap];
    const coupler = (k: number): string =>
      `M${n(l(-34))} ${n(k * leftWall)}L${n(l(-29))} ${n(k * R1)}H${n(l(-1.6))}` +
      `Q${n(l(0))} ${n(k * R1)} ${n(l(0))} ${n(k * (R1 - 1.6))}V${n(k * w)}`;
    const nipple = (k: number): string =>
      `M${n(r(0))} ${n(k * w)}V${n(k * (R2 - 1.6))}Q${n(r(0))} ${n(k * R2)} ` +
      `${n(r(1.6))} ${n(k * R2)}H${n(r(17))}L${n(r(22))} ${n(k * rightWall)}`;
    const inside =
      `M${n(l(-34))} ${n(-leftWall)}L${n(l(-29))} ${n(-R1)}H${n(l(0))}V${n(R1)}` +
      `H${n(l(-29))}L${n(l(-34))} ${n(leftWall)}Z` +
      `M${n(r(0))} ${n(-R2)}H${n(r(17))}L${n(r(22))} ${n(-rightWall)}V${n(rightWall)}` +
      `L${n(r(17))} ${n(R2)}H${n(r(0))}Z`;
    const poppet = (x: number, k: number): string =>
      box(x, -ph, 3, 2 * ph, 1.2) +
      box(k < 0 ? x - 8 : x + 3, -0.2 * a, 8, 0.4 * a, 0.5);
    const sleeve = (x0: number, x1: number, rr: number): string =>
      box(x0, -rr - 3.5, x1 - x0, 2.75, 0.75) + box(x0, rr + 0.75, x1 - x0, 2.75, 0.75);
    return (
      (gap > 0
        ? Sketch.fill(
            box(l(0) + WALL, -a - 0.5, 2 * gap - 2 * WALL, 2 * a + 1),
            Sketch.GROUND,
          )
        : "") +
      tint(inside, mated ? ACTIVE_FILL : Flow.TINT.rest) +
      Sketch.fill(
        poppet(l(mated ? -16 : -3), -1) + poppet(r(mated ? 9 : 0), 1),
        mated ? Sketch.KEY : Sketch.REST,
      ) +
      wall(coupler(-1) + coupler(1) + nipple(-1) + nipple(1)) +
      Sketch.fill(
        sleeve(l(-22), l(-12), R1) + sleeve(r(5), r(12), R2),
        Sketch.COLOR,
        Custom.SOLID,
      )
    );
  };
  return {
    shapes:
      Sketch.group(` class="${MATED}"`, halves(0, true)) +
      Sketch.group(` class="${DEMATED}"`, halves(9, false)),
    x0: -43.75,
    x1: 31.75,
    y0: -R1 - 4,
    y1: R1 + 4,
  };
};

/**
 * fan draws an axial fan in a duct, cut away: a casing a size larger than the duct,
 * with flanges, and a motor in the hub on two struts. Its casing is its pipe: the
 * walls take the color of its state and the casing fills while it runs, as a pump's
 * does. The blades are lit while it runs.
 */
const fan: LineKind = (a, px, tubes) => {
  const { inlet, outlet, leftWall, rightWall } = ends(a, px, tubes);
  const Rc = Math.max(a, 10) + 5;
  const taper = Math.max(6, Rc - Math.max(leftWall, rightWall));
  const e = 24 + taper;
  const side = (k: number): string =>
    `M${n(-e)} ${n(k * leftWall)}L-24 ${n(k * Rc)}H24L${n(e)} ${n(k * rightWall)}`;
  const inside =
    `M${n(-e - 0.5)} ${n(-leftWall)}L-24 ${n(-Rc)}H24L${n(e + 0.5)} ${n(-rightWall)}V${n(rightWall)}` +
    `L24 ${n(Rc)}H-24L${n(-e - 0.5)} ${n(leftWall)}Z`;
  const half = Part.FLANGE / 2;
  const [left, right] = [Part.flange(-e - half, inlet), Part.flange(e - half, outlet)];
  return {
    shapes:
      casingFill(inside) +
      F(
        Sketch.member(-8, -5, -8, -Rc + 0.8, 2.4),
        Sketch.member(-8, 5, -8, Rc - 0.8, 2.4),
      ) +
      F({ d: capsule(-7, 0, 20, 12, 6), lit: "M-11 -5.4H-3" }) +
      blades(8, 0, 8, { upright: true }) +
      F(Sketch.plate(5.5, -3.5, 5, 7, 2)) +
      Sketch.stroke(side(-1) + side(1), Sketch.COLOR, WALL, { className: CASING }) +
      Sketch.fill(
        [...left.rings, ...right.rings].join(""),
        Sketch.COLOR,
        Custom.SOLID,
      ) +
      Sketch.fill(left.seam + right.seam, Sketch.GROUND),
    x0: -e - half - 0.5,
    x1: e + half + 0.5,
    y0: -Rc - 0.75,
    y1: Rc + 0.75,
  };
};

const LINE = { disconnect, fan } as const satisfies Record<string, LineKind>;

/** LineKindName names a kind of body that sits on a line. */
export type LineKindName = keyof typeof LINE;

const FIXED = {
  thrust,
  injector,
  igniter,
  turbopump,
  generator,
  solidMotor: () => motor({}),
  hybridMotor: () => motor({ hybrid: true }),
  composite,
  steel,
  vent: (width) => stack({}, width),
  flare: (width) => stack({ flare: true }, width),
  actuator,
  climate,
  bath,
  chiller,
  electric,
  dyno,
} as const satisfies Record<
  string,
  (width: Sketch.Width, px: number, tubes?: Custom.Tubes) => Sketch.Sketch
>;

/** FixedKindName names a kind of body that keeps one size. */
export type FixedKindName = keyof typeof FIXED;

/**
 * Behavior names what a body shows: a fire, a machine that runs, a part that reports
 * its state, a position it follows, or nothing.
 */
export type Behavior = "fire" | "machine" | "report" | "position" | "still";

/**
 * looksOf returns the parts and looks of a body whose drawing is shapes, width wide.
 * The medium takes the node's color, and in a casing that is its pipe, the color of
 * the machine's state. A fire shows only while on. A machine's moving parts and heater
 * are lit, and a casing that is its pipe fills, while it runs. A quick disconnect shows
 * the halves of its state, and an actuator's rod moves with its position.
 */
const looksOf = (
  shapes: string,
  width: number,
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(Custom.SOLID)) {
    parts.push(part("solid", "Medium", Custom.SOLID));
    looks.push(Custom.createSolidLook(Custom.NODE));
  }
  if (has(WALL_CLASS)) {
    parts.push(part("wall", "Walls", WALL_CLASS));
    looks.push({ key: "wall", part: "wall", stroke: Custom.NODE });
  }
  if (has(CASING)) {
    parts.push(
      part("casing", "Casing", CASING),
      part("rest", "Medium at rest", REST),
      part("fill", "Fill", FILL),
    );
    looks.push(
      { key: "casing", part: "casing", stroke: Custom.ENTRY },
      { key: "rest", part: "rest", fill: Custom.ENTRY },
      { key: "fill", part: "fill", when: Custom.whenActive(1), fill: Custom.ENTRY },
    );
  }
  if (has(ROTOR)) {
    parts.push(part("rotor", "Rotor", ROTOR));
    looks.push({
      key: "rotor",
      part: "rotor",
      when: Custom.whenActive(1),
      stroke: Custom.LIT,
    });
  }
  if (has(HEATER)) {
    parts.push(part("heater", "Heater", HEATER));
    looks.push({
      key: "heater",
      part: "heater",
      when: Custom.whenActive(1),
      stroke: Custom.LIT,
    });
  }
  if (has(FIRE)) {
    parts.push(part("fire", "Fire", FIRE));
    looks.push({ key: "fire", part: "fire", when: Custom.whenActive(0), hidden: true });
  }
  if (has(MATED)) {
    parts.push(part("mated", "Mated", MATED), part("demated", "Demated", DEMATED));
    looks.push(
      { key: "mated", part: "mated", when: Custom.whenActive(0), hidden: true },
      { key: "demated", part: "demated", when: Custom.whenActive(1), hidden: true },
    );
  }
  if (has(ROD)) {
    parts.push(part("rod", "Rod", ROD));
    const travel = n((TRAVEL / width) * 1e4) / 1e4;
    looks.push({
      key: "rod",
      part: "rod",
      motion: {
        type: "move",
        state: Custom.VALUE,
        from: { x: -travel, y: 0 },
        to: { x: travel, y: 0 },
      },
    });
  }
  return { parts, looks };
};

/** BEHAVIORS give each behavior its states, commands, and clicks. */
const BEHAVIORS: Record<
  Behavior,
  Pick<Sketch.BuiltinParams, "family" | "states" | "interactions">
> = {
  // A fire takes its commands but no click, as the thruster always has.
  fire: { family: "switch", interactions: [] },
  machine: { family: "pump" },
  report: { family: "contact" },
  position: { states: Custom.VALUE_STATES, interactions: [] },
  still: {},
};

const build = (
  laid: Sketch.Layout,
  shapes: string,
  behavior: Behavior,
): schematic.symbol.Spec =>
  Sketch.createBuiltin(laid, {
    ...BEHAVIORS[behavior],
    ...looksOf(shapes, laid.width),
  });

/** INLINE places the handles of a body on a line where its pipe enters and leaves. */
const INLINE: readonly Sketch.Port[] = [
  ["1", "left"],
  ["2", "right"],
];

/**
 * drawOnLine returns a body of kind that sits on a pipe of outer width tube. Its
 * drawing centers on the point where the pipe meets it, so the pipe runs under it to
 * its center, and its handles sit where the pipe enters and leaves.
 */
export const drawOnLine = (
  kind: LineKindName,
  behavior: Behavior,
  tube: number = Tube.DEFAULT_WIDTH,
  scale?: number,
  tubes?: Custom.Tubes,
): schematic.symbol.Spec => {
  const px = Primitive.resolveScale(scale);
  const sketch = LINE[kind](tube / (2 * px), px, tubes);
  return build(Sketch.layoutOnLine(sketch, INLINE), sketch.shapes, behavior);
};

/** drawFixed returns a body of kind, which keeps one size. */
export const drawFixed = (
  kind: FixedKindName,
  behavior: Behavior,
): schematic.symbol.Spec => {
  const sketch = FIXED[kind]((_, fallback = Tube.DEFAULT_WIDTH) => fallback, 1);
  return build(Sketch.layout(sketch), sketch.shapes, behavior);
};

// Hold the inlet at its saved position. Only the straight section above it changes.
const sizedStack = (flare: boolean, behavior: Behavior): Custom.Sized => {
  const initial = stack({ flare }, () => Tube.DEFAULT_WIDTH);
  const dimensions = {
    width: initial.x1 - initial.x0,
    height: initial.y1 - initial.y0,
  };
  const inlet = -STACK.tee - initial.y0;
  const anchor = {
    x: (initial.handles![0][2][0] - initial.x0) / dimensions.width,
    y: inlet / dimensions.height,
  };
  const measure = (
    config?: schematic.SymbolNodeConfig,
    tubes?: Custom.Tubes,
    scale = config?.scale,
  ) => {
    const px = Primitive.resolveScale(scale);
    const pipe = tubes?.get("1");
    const width = pipe == null ? Tube.DEFAULT_WIDTH : (pipe - WALL) / px + WALL;
    const inletRadius = pipe == null ? Tube.DEFAULT_WIDTH / 2 : pipe / (2 * px);
    const min = Math.max(24, inletRadius + Sketch.FILLET + (flare ? 6 : 1));
    const value = Math.max(min, config?.stackHeight ?? STACK.height - STACK.tee);
    return { value, min, width, inletRadius };
  };
  const cache = new Map<string, schematic.symbol.Spec>();
  return {
    frame: { dimensions, anchor, mount: "1" },
    dimensions: (config, tubes) => {
      const { value, min } = measure(config, tubes);
      return [
        {
          key: "stackHeight",
          label: "Stack height",
          min,
          max: 10000,
          value,
          at: { x: dimensions.width / 2, y: inlet - value },
          axis: "y",
          multiplier: -1,
        },
      ];
    },
    draw: (tubes, scale, config) => {
      const { value, width, inletRadius } = measure(config, tubes, scale);
      const key = [value, width, inletRadius].join("/");
      const cached = cache.get(key);
      if (cached != null) return cached;
      const sketch = stack(
        { flare, height: STACK.tee + value, inletRadius },
        () => width,
      );
      const spec = build(Sketch.layout(sketch), sketch.shapes, behavior);
      const oldest = cache.keys().next();
      if (cache.size >= 32 && !oldest.done) cache.delete(oldest.value);
      cache.set(key, spec);
      return spec;
    },
  };
};

export const sized = (kind: FixedKindName, behavior: Behavior): Custom.Sized => {
  if (kind === "vent" || kind === "flare")
    return sizedStack(kind === "flare", behavior);
  return Sketch.sized(
    FIXED[kind],
    (layout, shapes) => build(layout, shapes, behavior),
    // Keep the saved origin at the left end and center the drawing on its axis.
    kind === "thrust"
      ? { dimensions: { width: 64.8, height: 33.6 }, anchor: { x: 0, y: 0.5 } }
      : undefined,
  );
};
