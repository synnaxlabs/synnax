// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color, type location } from "@synnaxlabs/x";

import { Part } from "@/schematic/node/common/part";
import { Sketch } from "@/schematic/node/common/sketch";

type Point = [x: number, y: number];

/** WALL is the width of a pipe's wall, and of the walls of a body. */
const WALL = 1.5;
/** PIPE is the outer width of a nozzle's pipe when it names none. */
const PIPE = 10;
/** STUB is how far a blind nozzle stands out of its wall, to the seam of its blind
 * flange, as a tank's does. */
const STUB = 12;
/** NECK is the length of pipe between a nozzle's fillets and its flange. */
const NECK = 2.5;
/** FLANGED is how far past its outline a flanged nozzle's line meets it: at the seam
 * of its flange pair, as a radar meets its flange. */
const FLANGED = Sketch.FILLET + NECK + Part.FACE + Part.SEAM / 2;
/** LIQUID and GAS are how strongly a liquid and a gas tint what holds them. */
const LIQUID = 0.3;
const GAS = 0.1;
/** FROST is how strongly gas frozen on a cold surface whitens it. */
const FROST = 0.2;
/** GLOW is how strongly a discharge lights an ion pump's cells. */
const GLOW = 0.28;

const GROUND = "var(--pluto-gray-l0)";
const COLOR = "var(--pluto-symbol-display)";
/** VACUUM is the inside of a vacuum space: the ground a step lifted, with no tint,
 * since a vacuum has no color. */
const VACUUM = "var(--pluto-gray-l1)";
/** HOLLOW is the wall of a vacuum space: the rest gray at half strength on the ground,
 * as the wall of a vacuum line is. */
const HOLLOW = "var(--pluto-gray-l7)";
/** KEY is the brightest ink of the theme. */
const KEY = "var(--pluto-gray-l11)";
/** REST is the ink of a mark that reads, but less than a lit one. */
const REST = "var(--pluto-gray-l9)";
/** QUIET is the ink of a display segment that is not lit. */
const QUIET = "var(--pluto-gray-l7)";
/** DEAD is the gray of a passage that holds no gas. */
const DEAD = "var(--pluto-gray-l6)";

/** BACK paints the steel behind, darker than the steel in front. */
const BACK: Sketch.Steel = {
  fill: "var(--pluto-gray-l2)",
  edge: "var(--pluto-gray-l4)",
};

/** SOLID marks the fills in the node's color: the medium that a part holds. */
const SOLID = "pluto--solid";
/** WALL_CLASS marks the walls of what holds a medium, in the node's color. */
const WALL_CLASS = "pluto-cryogenic__wall";
/** ROTOR marks the part of a machine that moves, which is lit while it runs. */
const ROTOR = "pluto-cryogenic__rotor";
/** HEATER marks a heater's element, which is lit while it heats. */
const HEATER = "pluto-cryogenic__heater";
/** LAMP marks the segments and lights of a display, which are lit while on. */
const LAMP = "pluto-cryogenic__lamp";
/** FROST_CLASS marks the frost on a cold surface, which shows only while cold. */
const FROST_CLASS = "pluto-cryogenic__frost";
/** GLOW_CLASS marks a discharge or a filament, which shows only while on. */
const GLOW_CLASS = "pluto-cryogenic__glow";
/** FIELD marks a magnet's field, which shows only while it carries current. */
const FIELD = "pluto-cryogenic__field";
/** GAS_CLASS marks the gas that fills a heat switch's gap, which shows only while it
 * conducts. */
const GAS_CLASS = "pluto-cryogenic__gas";
/** READING marks the segments of a display that light up to the value read. */
const READING = "pluto-cryogenic__reading";

const n = (v: number): number => Math.round(v * 100) / 100;
const xy = ([x, y]: Point): string => `${n(x)} ${n(y)}`;

/** polyline is a path through pts. */
const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

/** rect is a rectangle from (x0, y0) to (x1, y1), with corners of radius r. */
const rect = (x0: number, y0: number, x1: number, y1: number, r: number = 0): string =>
  Sketch.rounded(
    (x0 + x1) / 2,
    (y0 + y1) / 2,
    x1 - x0,
    y1 - y0,
    Math.min(r, (x1 - x0) / 2, (y1 - y0) / 2),
  );

/** dot is a circle of radius r at (x, y). */
const dot = (x: number, y: number, r: number): string =>
  `M${n(x - r)} ${n(y)}A${n(r)} ${n(r)} 0 1 0 ${n(x + r)} ${n(y)}` +
  `A${n(r)} ${n(r)} 0 1 0 ${n(x - r)} ${n(y)}Z`;

/** solid draws d filled with fill and edged in edge, w wide. */
const solid = (d: string, fill: string, edge: string, w: number = 1): string =>
  `<path d="${d}" fill="${fill}" stroke="${edge}" stroke-width="${n(w)}" ` +
  `stroke-linejoin="round" />`;

const plate = Sketch.plate;

/** F paints shapes in the steel in front. */
const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/** walls strokes d in the node's color: the walls of what holds a medium. */
const walls = (d: string, w: number = WALL, cap: "round" | "butt" = "round"): string =>
  Sketch.stroke(d, COLOR, w, { cap, className: WALL_CLASS });

/** tint fills d in the node's color at opacity, as a medium fills what holds it. */
const tint = (d: string, opacity: number, className: string = SOLID): string =>
  Sketch.fill(d, COLOR, className, ` fill-opacity="${opacity}"`);

/** tube draws a passage w wide along d that a medium fills: its walls, the ground, and
 * the medium's tint. */
const tube = (d: string, w: number, opacity: number): string =>
  walls(d, w, "butt") +
  Sketch.stroke(d, GROUND, w - 2 * WALL, { cap: "butt" }) +
  Sketch.stroke(d, COLOR, w - 2 * WALL, {
    cap: "butt",
    className: WALL_CLASS,
    extra: ` stroke-opacity="${opacity}"`,
  });

/** passage draws a vacuum passage w wide along d: hollow walls around the ground. */
const passage = (d: string, w: number = PIPE): string =>
  Sketch.stroke(d, HOLLOW, w, { cap: "butt" }) +
  Sketch.stroke(d, GROUND, w - 2 * WALL, { cap: "butt" });

/** zigzag is a heater's element from x0 to x1 along y, a either side of it. */
const zigzag = (x0: number, x1: number, y: number, a: number = 3): string => {
  const count = Math.max(2, Math.round((x1 - x0) / 4.5));
  return polyline(
    Array.from({ length: count + 1 }, (_, i): Point => {
      const end = i === 0 || i === count;
      return [x0 + ((x1 - x0) * i) / count, end ? y : y + (i % 2 === 1 ? -a : a)];
    }),
  );
};

/** heater draws a heater's element d, w wide, lit while it heats. */
const heater = (d: string, w: number): string =>
  Sketch.stroke(d, REST, w, { className: HEATER });

/** clipped is the part of the segment from p to q inside box, or nothing. */
const clipped = ([x0, y0]: Point, [x1, y1]: Point, box: Sketch.Box): string => {
  const [dx, dy] = [x1 - x0, y1 - y0];
  let [t0, t1] = [0, 1];
  for (const [p, q] of [
    [-dx, x0 - box.x0],
    [dx, box.x1 - x0],
    [-dy, y0 - box.y0],
    [dy, box.y1 - y0],
  ]) {
    if (p === 0) {
      if (q < 0) return "";
      continue;
    }
    if (p < 0) t0 = Math.max(t0, q / p);
    else t1 = Math.min(t1, q / p);
  }
  if (t0 >= t1) return "";
  return `M${xy([x0 + dx * t0, y0 + dy * t0])}L${xy([x0 + dx * t1, y0 + dy * t1])}`;
};

/** below is the part of the closed outline pts at or below y. */
const below = (pts: Point[], y: number): Point[] =>
  pts.flatMap((p, i): Point[] => {
    const q = pts[(i + 1) % pts.length];
    const out: Point[] = p[1] >= y ? [p] : [];
    if (p[1] >= y !== q[1] >= y)
      out.push([p[0] + ((q[0] - p[0]) * (y - p[1])) / (q[1] - p[1]), y]);
    return out;
  });

/** chord is the line across the closed outline pts at y. */
const chord = (pts: Point[], y: number): string => {
  const xs = pts.flatMap((p, i) => {
    const q = pts[(i + 1) % pts.length];
    if (p[1] >= y === q[1] >= y) return [];
    return [p[0] + ((q[0] - p[0]) * (y - p[1])) / (q[1] - p[1])];
  });
  return `M${n(Math.min(...xs))} ${n(y)}H${n(Math.max(...xs))}`;
};

// ---- Bodies

/** OUT is the way out of a body through each of its sides. */
const OUT: Record<location.Outer, Point> = {
  left: [-1, 0],
  right: [1, 0],
  top: [0, -1],
  bottom: [0, 1],
};

/** Flanges are the rings and seams of flange pairs, so all of them draw in two
 * paths. */
interface Flanges {
  rings: string;
  seams: string;
}

/** flangeAt is the flange pair whose seam is at (x, y), on a pipe of half width a that
 * leaves a body through side. */
const flangeAt = ([x, y]: Point, side: location.Outer, a: number): Flanges => {
  const [dx, dy] = OUT[side];
  const across = a + Part.OUT;
  const k = Part.SEAM / 2 + Part.FACE / 2;
  const piece = (o: number, len: number, r: number): string =>
    dx === 0
      ? rect(x - across, y + dy * o - len / 2, x + across, y + dy * o + len / 2, r)
      : rect(x + dx * o - len / 2, y - across, x + dx * o + len / 2, y + across, r);
  return {
    rings: piece(-k, Part.FACE, 0.75) + piece(k, Part.FACE, 0.75),
    seams: piece(0, Part.SEAM, 0),
  };
};

/** flanges draws flange pairs: their rings in c, and their seams in the ground. */
const flanges = (list: Flanges[], c: string): string =>
  Sketch.fill(list.map((f) => f.rings).join(""), c) +
  Sketch.fill(list.map((f) => f.seams).join(""), GROUND);

/** Nozzle is a pipe that leaves a body square to one side. */
interface Nozzle {
  side: location.Outer;
  /** at is where its axis crosses the side, along it. */
  at: number;
  /** size is the outer width of its pipe. */
  size?: number;
  /** blind closes it with a blind flange STUB out of the wall. */
  blind?: boolean;
  /** flanged ends it in a flange pair past its fillets. */
  flanged?: boolean;
  /** reach is how far past the outline its pipe's walls run to its port. */
  reach?: number;
}

/** Body is an outline that its nozzles open. */
interface Body {
  /** inside is the outline that its medium or its vacuum fills. */
  inside: string;
  walls: string;
  /** points follow the inside. */
  points: Point[];
  /** ports are where the lines of its open nozzles meet it, in order. */
  ports: Point[];
  flanges: Flanges[];
}

/**
 * body cuts each nozzle into the closed outline pts, which runs clockwise. A plain
 * nozzle's line meets it past its fillets, a flanged nozzle's at the seam of its
 * flange pair, and a blind nozzle ends in a blind flange.
 */
const body = (pts: Point[], nozzles: Nozzle[]): Body => {
  const reach = (z: Nozzle): number | undefined =>
    z.reach ?? (z.blind === true ? STUB : z.flanged === true ? FLANGED : undefined);
  const opened = Sketch.open(
    pts,
    nozzles.map((z) => ({ side: z.side, at: z.at, size: z.size, reach: reach(z) })),
  );
  return {
    inside: opened.outline,
    walls: opened.walls,
    points: opened.points,
    ports: opened.ports.filter((_, i) => nozzles[i].blind !== true),
    flanges: nozzles.flatMap((z, i) =>
      z.blind === true || z.flanged === true
        ? [flangeAt(opened.ports[i], z.side, (z.size ?? PIPE) / 2)]
        : [],
    ),
  };
};

/** reachTo returns how far past pts a nozzle's walls run to reach the line at, along
 * its axis, such as the wall of a jacket around it. */
const reachTo = (pts: Point[], z: Nozzle, at: number): number => {
  const [port] = Sketch.open(pts, [{ ...z, reach: 0 }]).ports;
  const [dx, dy] = OUT[z.side];
  return (dx + dy) * (at - (dx === 0 ? port[1] : port[0]));
};

/** evacuated draws a body that holds a vacuum: its hollow wall around a dark inside,
 * with its flanges and any others in the same gray. */
const evacuated = (b: Body, others: Flanges[] = []): string => {
  const all = [...b.flanges, ...others];
  return (
    Sketch.fill(b.inside, VACUUM) +
    Sketch.stroke(b.walls, HOLLOW, WALL) +
    (all.length > 0 ? flanges(all, HOLLOW) : "")
  );
};

interface Held {
  /** surface is the height of the liquid's top, or absent when the body holds gas. */
  surface?: number;
  /** full fills the body with liquid. */
  full?: boolean;
}

/**
 * held draws a body that holds a medium in the node's color: a gas fills it, and a
 * liquid fills it up to its surface, which a line marks. Its walls take the node's
 * color.
 */
const held = (b: Body, { surface, full = false }: Held = {}): string =>
  Sketch.fill(b.inside, GROUND) +
  tint(b.inside, full ? LIQUID : GAS) +
  (surface == null ? "" : tint(`${polyline(below(b.points, surface))}Z`, LIQUID)) +
  walls(b.walls + (surface == null ? "" : chord(b.points, surface)));

/** surfaceOf is the height of the surface of a liquid that fills the share level of a
 * body from y0 to y1. */
const surfaceOf = (y0: number, y1: number, level: number): number =>
  y1 - level * (y1 - y0);

/** screen is the dark window of a display. */
const screen = (x: number, y: number, w: number, h: number): string =>
  Sketch.fill(rect(x, y, x + w, y + h, 1.5), GROUND);

/** segments are the segments from i0 up to i1 of the count in a display's window. */
const segments = (
  x: number,
  y: number,
  w: number,
  h: number,
  count: number,
  [i0, i1]: [number, number],
): string => {
  const seg = (w - 4) / count;
  let d = "";
  for (let i = i0; i < i1; i++)
    d += rect(
      x + 2 + i * seg + 0.4,
      y + 2,
      x + 2 + (i + 1) * seg - 0.4,
      y + h - 2,
      0.4,
    );
  return d;
};

/** can is the path of a cup open at y0, from x0 to x1, with its floor at y1 and its
 * corners of radius r. */
const can = (x0: number, x1: number, y0: number, y1: number, r: number): string =>
  `M${x0} ${y0}V${y1 - r}Q${x0} ${y1} ${x0 + r} ${y1}H${x1 - r}` +
  `Q${x1} ${y1} ${x1} ${y1 - r}V${y0}`;

/** shell draws a thin steel wall along d, such as a shield. */
const shell = (d: string): string =>
  Sketch.stroke(d, Sketch.STEEL.edge, 3.6) + Sketch.stroke(d, Sketch.STEEL.fill, 1.6);

/** FLANGE_REACH is how far past its outline a flanged nozzle reaches. */
const FLANGE_REACH = FLANGED + Part.SEAM / 2 + Part.FACE;
/** BLIND_REACH is how far past its outline a blind nozzle reaches. */
const BLIND_REACH = STUB + Part.SEAM / 2 + Part.FACE;

// ---- Vacuum

/**
 * chamber draws a vacuum chamber that lies down on saddles, cut open: a dark inside
 * behind a hollow wall. Its right head is a door on a flange pair, with a viewport in
 * its blanked port. Its pumping port is below, and its spare ports are blanked.
 */
const chamber = (): Sketch.Sketch => {
  const [w, h] = [168, 104];
  const [a, dome] = [h / 2, h / 4];
  const b = body(Sketch.capsulePoints(0, 0, w, h, dome), [
    { side: "bottom", at: -6, flanged: true },
    { side: "top", at: -44, blind: true },
    { side: "top", at: 4, blind: true },
    { side: "left", at: 0, blind: true },
    { side: "right", at: 0, blind: true },
  ]);
  const low = a + 16;
  const saddles = [-0.28 * w, 0.28 * w].flatMap((x): Sketch.Shape[] => [
    plate(x - 14, a - 1, 28, 3.5),
    {
      d:
        `M${n(x - 10)} ${a + 2.5}L${n(x - 13)} ${low - 3}H${n(x + 13)}` +
        `L${n(x + 10)} ${a + 2.5}Z`,
      lit: `M${n(x)} ${a + 3.5}V${low - 4}`,
    },
    plate(x - 16, low - 3, 32, 3),
  ]);
  const glass = rect(w / 2 + 2, -2.5, w / 2 + 7.75, 2.5, 0.75);
  return {
    shapes:
      F(...saddles) +
      evacuated(b, [flangeAt([w / 2 - dome, 0], "right", a)]) +
      Sketch.fill(glass, KEY, undefined, ' fill-opacity="0.28"'),
    x0: -w / 2 - BLIND_REACH,
    x1: w / 2 + BLIND_REACH,
    y0: -a - BLIND_REACH,
    y1: low + 0.5,
    handles: [["1", "bottom", b.ports[0]]],
  };
};

/**
 * gauge draws an active vacuum gauge on its flange: a neck, and a body with its
 * electronics and a display that lights up to the value it reads. Pirani, ion, cold
 * cathode, and capacitance gauges share it.
 */
const gauge = (): Sketch.Sketch => {
  const [x, y, w, h] = [-8, -43, 16, 7];
  const lit = segments(x, y, w, h, 5, [0, 5]);
  return {
    shapes:
      F(plate(-5.5, -15, 11, 14, 1)) +
      flanges([flangeAt([0, 0], "bottom", 5)], HOLLOW) +
      F(plate(-11, -48, 22, 34, 3.5), plate(-3.5, -52, 7, 4, 1)) +
      screen(x, y, w, h) +
      Sketch.fill(lit, QUIET) +
      Sketch.fill(lit, KEY, READING) +
      Sketch.stroke("M-6 -24H6M-6 -20.5H6", Sketch.STEEL.edge, 1),
    x0: -11.5,
    x1: 11.5,
    y0: -52.5,
    y1: Part.SEAM / 2 + Part.FACE,
    handles: [["1", "bottom", [0, 0]]],
  };
};

/** Head sizes a two stage cold head: the length and width of each stage. */
interface Head {
  l1: number;
  l2: number;
  w1: number;
  w2: number;
}

/** HEAD is a cold head on its own. */
const HEAD: Head = { l1: 52, l2: 56, w1: 20, w2: 10 };
/** CRYOPUMP_HEAD is the cold head that cools a cryopump's arrays. */
const CRYOPUMP_HEAD: Head = { l1: 11, l2: 12, w1: 14, w2: 7 };
/** FITS are the heights of a cold head's helium supply and return fittings, out from
 * its flange on the side of its motor. */
const FITS = [35, 19];
/** FIT is the x of the faces of a cold head's fittings, where its hoses meet them. */
const FIT = 27;

/**
 * coldHead draws a two stage cold head from its mounting flange at (0, y0): the motor
 * on one side and the cold finger on the other, cut open to show its regenerators.
 * Its finger points down when s is 1 and up when s is -1, and its helium fittings face
 * right. Helium fills the finger, and the displacer is lit while the head runs. A
 * pulse tube shares the drawing.
 */
const coldHead = (y0: number, s: 1 | -1, { l1, l2, w1, w2 }: Head): string => {
  const Y = (t0: number, t1: number): [number, number] =>
    s > 0 ? [y0 + t0, y0 + t1] : [y0 - t1, y0 - t0];
  const pl = (
    x0: number,
    x1: number,
    t0: number,
    t1: number,
    r: number,
  ): Sketch.Shape => {
    const [a, b] = Y(t0, t1);
    return plate(x0, a, x1 - x0, b - a, r);
  };
  const [t1, t2] = [l1 + 5, l1 + 5 + l2];
  let [finger, fingerWalls, regen, hatch] = ["", "", "", ""];
  const stages: Array<[hw: number, t0: number, t1: number]> = [
    [w1 / 2, 0, l1],
    [w2 / 2, t1, t2],
  ];
  const matrices: Array<[hw: number, t0: number, t1: number]> = [
    [w1 / 2 - 3.2, 5, l1 - 7],
    [w2 / 2 - 2.3, t1 + 4, t2 - 8],
  ];
  for (const [hw, a, b] of stages) {
    const [ya, yb] = Y(a, b);
    finger += rect(-hw, ya, hw, yb);
    fingerWalls += `M${n(-hw)} ${n(ya)}V${n(yb)}M${n(hw)} ${n(ya)}V${n(yb)}`;
  }
  for (const [hw, a, b] of matrices) {
    if (hw < 2 || b - a < 4) continue;
    const [ya, yb] = Y(a, b);
    regen += rect(-hw, ya, hw, yb, 1);
    const box = { x0: -hw, x1: hw, y0: ya, y1: yb };
    const count = Math.ceil((yb - ya + 2 * hw) / 3.2);
    for (let i = 0; i < count; i++) {
      const y = ya + i * 3.2;
      hatch += clipped([-hw, y], [hw, y - 2 * hw], box);
    }
  }
  const [r0, r1] = Y(t1 - 9, t1 + 6);
  return (
    Sketch.fill(finger, GROUND) +
    tint(finger, GAS) +
    walls(fingerWalls, WALL, "butt") +
    (regen === ""
      ? ""
      : Sketch.fill(regen, GROUND) +
        Sketch.stroke(hatch, REST, 0.8, { extra: ' stroke-opacity="0.55"' }) +
        Sketch.stroke(regen, REST, 1.1, { className: ROTOR })) +
    Sketch.stroke(`M0 ${n(r0)}V${n(r1)}`, REST, 1.4, { className: ROTOR }) +
    F(
      ...FITS.map((t) => pl(20, FIT, -t - 3.5, -t + 3.5, 1.2)),
      pl(-w1 / 2 - 6, w1 / 2 + 6, l1, t1, 1.2),
      pl(-w2 / 2 - 5, w2 / 2 + 5, t2, t2 + 5, 1.2),
      pl(-26, 26, -5, 0, 1),
      pl(-20, 20, -45, -5, 4),
      pl(-15, 15, -49, -45, 1.5),
    )
  );
};

/** fits places the handles of a cold head's supply and return fittings, keyed from
 * first, for a head whose flange is at y0 and whose finger points as s does. */
const fits = (y0: number, s: 1 | -1, first: number): Sketch.Handle[] =>
  FITS.map((t, i) => [String(first + i), "right", [FIT, y0 - s * t]]);

/** coldHeadKind draws a cold head on its own, its finger down. */
const coldHeadKind = (): Sketch.Sketch => ({
  shapes: coldHead(0, 1, HEAD),
  x0: -26.5,
  x1: FIT + 0.5,
  y0: -49.5,
  y1: HEAD.l1 + HEAD.l2 + 10.5,
  handles: fits(0, 1, 1),
});

/**
 * cryopump draws a cryopump cut open: a can with its inlet on top, a louvered baffle
 * on the first stage shield, and a stack of array fins on the second stage. A cold
 * head from below cools both. While it runs, frozen gas whitens the arrays.
 */
const cryopump = (): Sketch.Sketch => {
  const [w, h] = [66, 64];
  const b = body(Sketch.boxPoints(0, 0, w, h, 8), [
    { side: "top", at: 0, flanged: true },
    { side: "right", at: -12, blind: true },
  ]);
  const louvers = [-18, -9, 0, 9, 18].map((x) => `M${x - 3} -20L${x + 3} -25`).join("");
  const arrays = [-17, -11.5, -6];
  return {
    shapes:
      evacuated(b) +
      coldHead(h / 2, -1, CRYOPUMP_HEAD) +
      shell(can(-26, 26, -22, 16, 5)) +
      Sketch.stroke(`${louvers}M0 -18V-1`, REST, WALL) +
      Sketch.fill(
        arrays.map((y) => rect(-16, y - 1, 16, y + 3.6, 2.2)).join(""),
        KEY,
        FROST_CLASS,
        ` fill-opacity="${FROST}"`,
      ) +
      F(...arrays.map((y) => plate(-14, y, 28, 2.6, 1))) +
      Sketch.stroke(louvers, KEY, 3.6, {
        className: FROST_CLASS,
        extra: ` stroke-opacity="${FROST * 0.6}"`,
      }),
    x0: -w / 2 - WALL / 2,
    x1: w / 2 + BLIND_REACH,
    y0: -h / 2 - FLANGE_REACH,
    y1: h / 2 + 49.5,
    handles: [["1", "top", b.ports[0]], ...fits(h / 2, -1, 2)],
  };
};

/**
 * ionPump draws an ion pump from its end: the pump body between two magnets, cut open
 * to show its anode cells between the titanium cathodes. While high voltage is on, a
 * discharge glows in each cell. The feedthrough below takes the high voltage cable.
 */
const ionPump = (): Sketch.Sketch => {
  const [w, h] = [28, 50];
  const b = body(Sketch.boxPoints(0, 0, w, h, 8), [
    { side: "top", at: 0, flanged: true },
  ]);
  const cells = [-14, 0, 14].map((y) => rect(-5.5, y - 5, 5.5, y + 5, 1)).join("");
  const magnet = (x: number): Sketch.Shape => ({
    d: rect(x, -30, x + 12, 30, 2),
    lit: `M${n(x + 1.2)} -29.4H${n(x + 10.8)}`,
  });
  return {
    shapes:
      F(magnet(-27), magnet(15)) +
      evacuated(b) +
      Sketch.stroke("M-9.5 -21V21M9.5 -21V21", REST, WALL, { cap: "butt" }) +
      Sketch.fill(cells, GROUND) +
      Sketch.fill(cells, KEY, GLOW_CLASS, ` fill-opacity="${GLOW}"`) +
      Sketch.stroke(cells, REST, WALL) +
      F(plate(-4, 25, 8, 6, 1), plate(-6, 31, 12, 9, 2)),
    x0: -27.5,
    x1: 27.5,
    y0: -h / 2 - FLANGE_REACH,
    y1: 40.5,
    handles: [
      ["1", "top", b.ports[0]],
      ["2", "bottom", [0, 40]],
    ],
  };
};

/**
 * coldTrap draws a cold trap in a vacuum line, cut open: a reservoir of liquid
 * nitrogen hangs from the top flange, and the gas passes around it. Vapor freezes on
 * its cold wall. The nitrogen boils off through the neck.
 */
const coldTrap = (): Sketch.Sketch => {
  const [w, h] = [54, 84];
  const b = body(Sketch.boxPoints(0, 0, w, h, 8), [
    { side: "left", at: -20, flanged: true },
    { side: "bottom", at: 0, flanged: true },
  ]);
  const [cy, rh] = [6, 56];
  const reservoir = body(Sketch.boxPoints(0, cy, 30, rh, 8), []);
  return {
    shapes:
      evacuated(b) +
      Sketch.stroke(reservoir.inside, KEY, 5, { extra: ` stroke-opacity="${FROST}"` }) +
      tube(`M0 ${cy - rh / 2 + 1}V-59`, 12, GAS) +
      held(reservoir, { surface: surfaceOf(cy - rh / 2, cy + rh / 2, 0.62) }) +
      F(plate(-11, -46, 22, 4.5, 1), plate(-9, -64, 18, 4, 1.2)) +
      Sketch.stroke("M-5.5 -60V-58M5.5 -60V-58", Sketch.STEEL.edge, WALL),
    x0: -w / 2 - FLANGE_REACH,
    x1: w / 2 + WALL / 2,
    y0: -64.5,
    y1: h / 2 + FLANGE_REACH,
    handles: [
      ["1", "left", b.ports[0]],
      ["2", "bottom", b.ports[1]],
      ["3", "top", [0, -64]],
    ],
  };
};

/**
 * rga draws a residual gas analyzer: its probe in a nipple, with the ion source at the
 * open end and the quadrupole rods behind it, and the electronics above. While the
 * filament is on, it glows and the display shows the spectrum.
 */
const rga = (): Sketch.Sketch => {
  const spectrum = [3, 10, 5, 13, 4, 7]
    .map((t, i) => rect(-6.6 + i * 2.3, -70 - t, -5.1 + i * 2.3, -70))
    .join("");
  return {
    shapes:
      passage("M0 1V-40") +
      Sketch.stroke("M-1.6 -11V-37M1.6 -11V-37", REST, 1, { cap: "butt" }) +
      Sketch.stroke(rect(-2.9, -11, 2.9, -3, 1), REST, 0.9) +
      Sketch.stroke("M-1.6 -6.4Q0 -4.6 1.6 -6.4", KEY, 1.2, { className: GLOW_CLASS }) +
      flanges(
        [flangeAt([0, 0], "bottom", 5), flangeAt([0, -40], "bottom", 5)],
        HOLLOW,
      ) +
      F(plate(-12, -92, 24, 49, 3.5)) +
      screen(-8.5, -86, 17, 18) +
      Sketch.stroke("M-7.5 -70H7.5", QUIET, 0.8) +
      Sketch.fill(spectrum, QUIET, LAMP) +
      Sketch.stroke("M-7 -60H7M-7 -56.5H7M-7 -53H7", Sketch.STEEL.edge, 1),
    x0: -12.5,
    x1: 12.5,
    y0: -92.5,
    y1: Part.SEAM / 2 + Part.FACE,
    handles: [["1", "bottom", [0, 0]]],
  };
};

/**
 * leakDetector draws a helium leak detector: a steel case with its test port on top.
 * A window shows the turbo that pumps the test port, lit while it runs, and the
 * display shows the leak rate.
 */
const leakDetector = (): Sketch.Sketch => {
  const xp = -24;
  const blades = Array.from({ length: 10 }, (_, k) => {
    const t = (k * Math.PI) / 5;
    const [r0, r1] = [3, 7.4];
    return (
      `M${xy([xp + r0 * Math.cos(t), r0 * Math.sin(t)])}` +
      `L${xy([xp + r1 * Math.cos(t + 0.42), r1 * Math.sin(t + 0.42)])}`
    );
  }).join("");
  const [x, y, w, h] = [-4, -18, 38, 10];
  return {
    shapes:
      F({ d: rect(-42, -27, 42, 27, 5), lit: "M-37 -26.4H37" }) +
      F(
        plate(12, -32.5, 3.5, 5.5, 0.5),
        plate(28.5, -32.5, 3.5, 5.5, 0.5),
        plate(10, -36.5, 24, 4, 1.5),
        plate(xp - 5.5, -33, 11, 5, 1),
        plate(8, 5, 9, 4, 1),
        plate(21, 5, 9, 4, 1),
        plate(-36, 27, 11, 3, 1),
        plate(25, 27, 11, 3, 1),
      ) +
      solid(rect(-37, -21, -11, 21, 2), GROUND, BACK.edge) +
      passage(`M${xp} -28V-7M${xp} 7V21`, 8) +
      solid(dot(xp, 0, 9.2), GROUND, HOLLOW, WALL) +
      Sketch.stroke(blades + dot(xp, 0, 2.6), REST, 1.1, { className: ROTOR }) +
      flanges([flangeAt([xp, -35], "top", 4.5)], HOLLOW) +
      screen(x, y, w, h) +
      Sketch.fill(segments(x, y, w, h, 8, [5, 8]), QUIET) +
      Sketch.fill(segments(x, y, w, h, 8, [0, 5]) + dot(1, 7, 2), QUIET, LAMP) +
      Sketch.stroke("M-4 -3H34", Sketch.STEEL.edge, 1),
    x0: -42.5,
    x1: 42.5,
    y0: -35 - Part.SEAM / 2 - Part.FACE,
    y1: 30.5,
    handles: [["1", "top", [xp, -35]]],
  };
};

/** LineKind draws a body that sits on a pipe of half width a, along x, with the pipe
 * meeting it at the origin. */
type LineKind = (a: number) => Sketch.Sketch;

/**
 * bakeOut draws a bake-out heater on a vacuum line: a quilted jacket around the line,
 * held by two straps, its element lit while it heats, and a connector on top for its
 * power lead.
 */
const bakeOut: LineKind = (a) => {
  const [L, h] = [132, a + 10];
  const seams = Array.from({ length: 9 }, (_, i) => -L / 2 + 13.2 * (i + 1))
    .map((x) => `M${n(x)} ${n(-h + 3)}V${n(h - 3)}`)
    .join("");
  return {
    shapes:
      solid(rect(-L / 2, -h, L / 2, h, 6), BACK.fill, Sketch.STEEL.edge) +
      Sketch.stroke(seams, BACK.edge, 1) +
      heater(zigzag(-40, 40, 0, 4.5), 1.2) +
      F(
        { d: rect(-51, -h - 1.5, -45, h + 1.5, 1) },
        { d: rect(45, -h - 1.5, 51, h + 1.5, 1) },
        plate(-9, -h - 9, 18, 9, 1.5),
      ),
    x0: -L / 2 - 0.5,
    x1: L / 2 + 0.5,
    y0: -h - 9.5,
    y1: h + 2,
  };
};

// ---- Cryogenic

/**
 * stage draws a temperature stage: the cold plate, the rods that it hangs from, and
 * the thermometer and the heater under it. The heater is lit while it heats.
 */
const stage = (): Sketch.Sketch => {
  const [w, reach] = [170, 49];
  const top = -3 - reach;
  return {
    shapes:
      F(...[-w / 2 + 10, w / 2 - 10].map((x) => plate(x - 1.6, top, 3.2, reach, 0.6))) +
      F(
        plate(-w / 2, -3.5, w, 7, 1.5),
        plate(-46, 3.5, 12, 7, 1),
        plate(16, 3.5, 30, 8, 1.5),
      ) +
      Sketch.fill(dot(-40, 7, 1.4), REST) +
      heater(zigzag(19, 43, 7.5, 2), 1.2),
    x0: -w / 2 - 0.5,
    x1: w / 2 + 0.5,
    y0: top - 0.5,
    y1: 12,
    handles: [
      ["1", "bottom", [-40, 10.5]],
      ["2", "bottom", [31, 11.5]],
    ],
  };
};

/**
 * heatSwitch draws a gas gap heat switch between two stages: copper ends whose fins
 * interleave in a thin tube, and a small sorption pump on a capillary. While its sorb
 * heats, helium fills the gap and the switch conducts.
 */
const heatSwitch = (): Sketch.Sketch => {
  const gap = rect(-10, -30, 10, 30);
  const fins =
    [-6.5, 0, 6.5].map((x) => `M${x} -30V9`).join("") +
    [-3.25, 3.25].map((x) => `M${x} 30V-9`).join("");
  const capillary = "M10 0H22";
  return {
    shapes:
      Sketch.fill(gap, GROUND) +
      tint(gap, LIQUID, `${SOLID} ${GAS_CLASS}`) +
      Sketch.stroke(`${fins}M-10 -30V30M10 -30V30`, REST, WALL, { cap: "butt" }) +
      F(
        plate(-42, -45, 84, 7, 1.5),
        plate(-42, 38, 84, 7, 1.5),
        plate(-12, -38, 24, 8, 1.2),
        plate(-12, 30, 24, 8, 1.2),
        plate(34, -6, 8, 12, 1.2),
      ) +
      Sketch.stroke(capillary, DEAD, 2.4, { cap: "butt" }) +
      Sketch.stroke(capillary, COLOR, 2.4, {
        cap: "butt",
        className: `${WALL_CLASS} ${GAS_CLASS}`,
      }) +
      solid(rect(22, -10, 34, 10, 3), GROUND, REST, 1.1) +
      Sketch.stroke("M25 -5H31M25 -1.7H31M25 1.7H31M25 5H31", QUIET, 1.2, {
        extra: ' stroke-dasharray="1 1.4"',
      }) +
      heater(
        polyline([
          [36.5, -4],
          [39.5, -2.7],
          [36.5, -1.3],
          [39.5, 0],
          [36.5, 1.3],
          [39.5, 2.7],
          [36.5, 4],
        ]),
        1,
      ),
    x0: -42.5,
    x1: 42.5,
    y0: -45.5,
    y1: 45.5,
    handles: [["1", "right", [42, 0]]],
  };
};

/**
 * dilution draws a dilution unit from its still at the top down to its mixing
 * chamber. The concentrated phase comes down the condensing line, coils around the
 * dilute return in the heat exchanger, and enters the mixing chamber above the phase
 * boundary. The dilute phase rises to the still, where a heater, lit while it heats,
 * boils off the helium-3 into the pumping line.
 */
const dilution = (): Sketch.Sketch => {
  const [span, cond] = [176, 30];
  const still = body(Sketch.boxPoints(0, 18, 46, 36, 8), [
    { side: "top", at: -8, size: 10 },
    { side: "bottom", at: -8, size: 7 },
  ]);
  const cy = span + 16;
  const [mw, mh] = [60, 32];
  const mixer = body(Sketch.capsulePoints(0, cy, mw, mh), [
    { side: "top", at: -8, size: 7 },
    { side: "top", at: 8, size: 5 },
  ]);
  const boundary = cy - 2;
  const [y0, y1, pitch] = [50, span - 14, 15];
  const coil = Array.from({ length: y1 - y0 + 1 }, (_, i): Point => [
    -8 + 11 * Math.sin((2 * Math.PI * i) / pitch),
    y0 + i,
  ]);
  const condensing =
    `M${cond} -24L${cond} ${y0 - 12}Q${cond} ${y0 - 2} ${n(coil[0][0] + 6)} ${y0 - 2}` +
    `L${polyline(coil.slice(1)).slice(1)}` +
    `Q8 ${y1 + 2} 8 ${y1 + 8}L8 ${boundary - 4}`;
  return {
    shapes:
      held(mixer, { full: true }) +
      tube(condensing, 5, LIQUID) +
      tube(`M-8 ${cy + 9}V34`, 7, LIQUID) +
      held(still, { surface: surfaceOf(0, 36, 0.42) }) +
      heater(zigzag(4, 18, 30, 2.4), 1.2) +
      F(plate(23, 10, cond - 25.5, 4, 1)) +
      walls(
        chord(Sketch.capsulePoints(0, cy, mw - 2 * WALL, mh - 2 * WALL), boundary),
        1.2,
      ),
    x0: -mw / 2 - WALL / 2,
    x1: cond + 2.5,
    y0: -24,
    y1: cy + mh / 2 + WALL / 2,
    handles: [
      ["1", "top", still.ports[0]],
      ["2", "top", [cond, -24]],
    ],
  };
};

/**
 * magnet draws a superconducting solenoid cut through its axis: two winding blocks
 * around the bore, held by the former's flanges. While it carries current, its field
 * goes up the bore and closes outside it, and the heater of the persistent switch
 * that bridges its leads is lit.
 */
const magnet = (): Sketch.Sketch => {
  const [ro, ri, hl] = [34, 11, 40];
  const blocks: Sketch.Box[] = [
    { x0: -ro, x1: -ri, y0: -hl, y1: hl },
    { x0: ri, x1: ro, y0: -hl, y1: hl },
  ];
  const outlines = blocks.map((b) => rect(b.x0, b.y0, b.x1, b.y1, 1.5)).join("");
  let hatch = "";
  for (let i = 0; i < 28; i++)
    for (const b of blocks)
      hatch += clipped([-40, -hl - 30 + i * 5], [40, -hl + 10 + i * 5], b);
  const [bx, X, ya] = [6, ro + 12, hl + 6];
  const loops = [-1, 1]
    .map(
      (k) =>
        `M${k * bx} ${-ya}C${k * bx} ${-ya - 24} ${k * X} ${-ya - 8} ${k * X} 0` +
        `C${k * X} ${ya + 8} ${k * bx} ${ya + 24} ${k * bx} ${ya}`,
    )
    .join("");
  const flange = (y: number): Sketch.Shape[] => [
    plate(-ro - 3, y, ro - ri + 3, 4, 1),
    plate(ri, y, ro - ri + 3, 4, 1),
  ];
  return {
    shapes:
      Sketch.stroke(`${loops}M${-bx} ${-ya}V${ya}M${bx} ${-ya}V${ya}`, KEY, 1, {
        className: FIELD,
        extra: ' stroke-dasharray="2 3" stroke-opacity="0.4"',
      }) +
      Sketch.fill(outlines, Sketch.STEEL.fill) +
      Sketch.stroke(hatch + outlines, Sketch.STEEL.edge, 1) +
      F(
        ...flange(-hl - 4),
        ...flange(hl),
        plate(-27, -52, 6, 8, 1),
        plate(21, -52, 6, 8, 1),
        plate(-9, -66, 18, 9, 2),
      ) +
      heater(zigzag(-6, 6, -61.5, 2), 1.2) +
      Sketch.stroke("M-24 -61.5H-9M9 -61.5H24", REST, WALL),
    x0: -X - 0.5,
    x1: X + 0.5,
    y0: -66.5,
    // The loops of the field reach 57 px below the middle.
    y1: 57.5,
    handles: [
      ["1", "top", [-24, -52]],
      ["2", "top", [24, -52]],
    ],
  };
};

/**
 * shield draws a radiation shield cut open: a can hung from its flange, cooled by a
 * tube of coolant brazed down one side, under the floor, and up the other.
 */
const shield = (): Sketch.Sketch => {
  const [hw, top, floor] = [56, -58, 62];
  const x = hw + WALL + 3.2;
  const end = top - 16;
  const out = x + 18;
  const low = floor + x - hw;
  const coolant = Sketch.curve(
    [
      [-out, end],
      [-x, end],
      [-x, low],
      [x, low],
      [x, end],
      [out, end],
    ],
    10,
  );
  return {
    shapes:
      tube(coolant, 6, LIQUID) +
      shell(can(-hw, hw, top + 6, floor, 10)) +
      F(plate(-hw - 1, top, 2 * hw + 2, 7, 1.5)),
    x0: -out,
    x1: out,
    y0: end - 3,
    y1: low + 3,
    handles: [
      ["1", "left", [-out, end]],
      ["2", "right", [out, end]],
    ],
  };
};

/**
 * dewar draws a liquid cylinder cut open: an inner vessel of cryogen inside a vacuum
 * jacket, on a base with casters. The liquid leaves up a dip tube from the bottom,
 * and the neck carries the gas to the vent. Both leave from the head on the neck.
 */
const dewar = (): Sketch.Sketch => {
  const [cy, w, h] = [6, 52, 160];
  const vessel = Sketch.capsulePoints(0, cy, w, h, w / 4);
  const neck: Nozzle = { side: "top", at: 0, size: 12 };
  const jacket = body(Sketch.capsulePoints(0, 0, 66, 184, 16.5), [neck]);
  const inner = body(vessel, [{ ...neck, reach: reachTo(vessel, neck, -104) }]);
  return {
    shapes:
      evacuated(jacket) +
      held(inner, { surface: surfaceOf(cy - h / 2, cy + h / 2, 0.64) }) +
      tube(`M0 ${cy + h / 2 - 8}V-106`, 5, LIQUID) +
      F(
        plate(-14, -114, 28, 10, 2),
        plate(-30, 92, 60, 4, 1),
        plate(-24, 96, 6, 3, 0.5),
        plate(18, 96, 6, 3, 0.5),
      ) +
      solid(
        dot(-21, 102.5, 4) + dot(21, 102.5, 4),
        Sketch.STEEL.fill,
        Sketch.STEEL.edge,
      ) +
      Sketch.fill(dot(-21, 102.5, 1.2) + dot(21, 102.5, 1.2), Sketch.STEEL.lit),
    x0: -33.75,
    x1: 33.75,
    y0: -114.5,
    y1: 107,
    handles: [
      ["1", "top", [7, -114]],
      ["2", "top", [-7, -114]],
    ],
  };
};

/**
 * separator draws a phase separator in a vacuum jacket: two phase flow enters on the
 * side, gas rises to the vent through a float valve, and liquid leaves from the
 * bottom.
 */
const separator = (): Sketch.Sketch => {
  const [w, h] = [44, 82];
  const vessel = Sketch.capsulePoints(0, 0, w, h, w / 4);
  const nozzles: Nozzle[] = [
    { side: "left", at: 6 },
    { side: "bottom", at: 0 },
    { side: "top", at: 0 },
  ];
  const jacket = body(Sketch.capsulePoints(0, 0, 60, 100, 15), nozzles);
  const inner = body(
    vessel,
    nozzles.map((z, i) => {
      const [px, py] = jacket.ports[i];
      return { ...z, reach: reachTo(vessel, z, z.side === "left" ? px : py) };
    }),
  );
  const surface = surfaceOf(-h / 2, h / 2, 0.52);
  const [bob, seat] = [surface - 2, -h / 2 + 7];
  return {
    shapes:
      evacuated(jacket) +
      held(inner, { surface }) +
      Sketch.stroke(`M0 ${n(bob - 5)}V${n(seat + 2)}`, REST, 1.4) +
      F(plate(-5.5, seat, 11, 2.6, 1)) +
      solid(dot(0, bob, 5.5), Sketch.STEEL.fill, Sketch.STEEL.lit),
    x0: jacket.ports[0][0],
    x1: 30 + WALL / 2,
    y0: jacket.ports[2][1],
    y1: jacket.ports[1][1],
    handles: [
      ["1", "left", jacket.ports[0]],
      ["2", "bottom", jacket.ports[1]],
      ["3", "top", jacket.ports[2]],
    ],
  };
};

const LINE = { bakeOut } as const satisfies Record<string, LineKind>;

/** LineKindName names a kind of body that sits on a line. */
export type LineKindName = keyof typeof LINE;

const FIXED = {
  chamber,
  gauge,
  cryopump,
  ionPump,
  coldTrap,
  rga,
  leakDetector,
  coldHead: coldHeadKind,
  stage,
  heatSwitch,
  dilution,
  magnet,
  shield,
  dewar,
  separator,
} as const satisfies Record<string, () => Sketch.Sketch>;

/** FixedKindName names a kind of body that keeps one size. */
export type FixedKindName = keyof typeof FIXED;

// ---- Specs

/**
 * Behavior names what a part shows: a machine that runs, a part that takes power, a
 * state it reports, a value it reads, or nothing.
 */
export type Behavior = "machine" | "power" | "report" | "reading" | "still";

const ACTIVE = "active";
/** VALUE is the key of the number state that holds the value a gauge reads. */
const VALUE = "value";

const READING_STATES: schematic.symbol.State[] = [
  { type: "number", key: VALUE, name: "Value", bounds: { lower: 0, upper: 100 } },
];

const NODE: schematic.symbol.Paint = { type: "node" };
/** LIT is the ink of a lit mark: the theme draws white as its brightest mark, so it is
 * white on a dark theme and black on a light one. */
const LIT: schematic.symbol.Paint = {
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

/** SHOWN_WHILE_ON are the parts that show only while their part is on. */
const SHOWN_WHILE_ON: Array<[className: string, key: string, name: string]> = [
  [FROST_CLASS, "frost", "Frost"],
  [GLOW_CLASS, "glow", "Glow"],
  [FIELD, "field", "Field"],
  [GAS_CLASS, "gas", "Gas"],
];

/** LIT_WHILE_ON are the parts whose strokes are lit while their part is on. */
const LIT_WHILE_ON: Array<[className: string, key: string, name: string]> = [
  [ROTOR, "rotor", "Rotor"],
  [HEATER, "heater", "Heater"],
];

/**
 * looksOf returns the parts and looks of a part whose drawing is shapes. A medium and
 * the walls that hold it take the node's color. While on, a moving part, a heater, and
 * a display are lit, and frost, a glow, a field, and gas show. A gauge's display
 * lights up to the value it reads.
 */
const looksOf = (shapes: string): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  const has = (className: string): boolean => shapes.includes(className);
  if (has(SOLID)) {
    parts.push(part("solid", "Medium", SOLID));
    looks.push({ key: "solid", part: "solid", fill: NODE });
  }
  if (has(WALL_CLASS)) {
    parts.push(part("wall", "Walls", WALL_CLASS));
    looks.push({ key: "wall", part: "wall", stroke: NODE });
  }
  for (const [className, key, name] of LIT_WHILE_ON)
    if (has(className)) {
      parts.push(part(key, name, className));
      looks.push({ key, part: key, when: when(1), stroke: LIT });
    }
  if (has(LAMP)) {
    parts.push(part("display", "Display", LAMP));
    looks.push({ key: "display", part: "display", when: when(1), fill: LIT });
  }
  for (const [className, key, name] of SHOWN_WHILE_ON)
    if (has(className)) {
      parts.push(part(key, name, className));
      looks.push({ key, part: key, when: when(0), hidden: true });
    }
  if (has(READING)) {
    parts.push(part("reading", "Reading", READING));
    looks.push({
      key: "reading",
      part: "reading",
      motion: { type: "level", state: VALUE, side: "left" },
    });
  }
  return { parts, looks };
};

/** BEHAVIORS give each behavior its states, commands, and clicks. */
const BEHAVIORS: Record<
  Behavior,
  Pick<Sketch.BuiltinParams, "family" | "states" | "interactions">
> = {
  machine: { family: "pump" },
  power: { family: "switch" },
  report: { family: "contact" },
  reading: { states: READING_STATES, interactions: [] },
  still: {},
};

const build = (
  laid: Sketch.Layout,
  shapes: string,
  behavior: Behavior,
): schematic.symbol.Spec =>
  Sketch.createBuiltin(laid, { ...BEHAVIORS[behavior], ...looksOf(shapes) });

/** ON_LINE places the handles of a body on a line: where its pipe enters and leaves,
 * and the lead on top. */
const ON_LINE: readonly Sketch.Port[] = [
  ["1", "left"],
  ["2", "right"],
  ["3", "top"],
];

/** TUBE is the outer width of the pipe a body on a line draws for when none holds
 * it. */
const TUBE = 10;

/**
 * drawOnLine returns a body of kind that sits on a pipe of outer width tube. Its
 * drawing centers on the point where the pipe meets it, so the pipe runs under it to
 * its center, and its handles sit where the pipe enters and leaves, and on top.
 */
export const drawOnLine = (
  kind: LineKindName,
  behavior: Behavior,
  tube: number = TUBE,
): schematic.symbol.Spec => {
  const sketch = LINE[kind](tube / 2);
  return build(Sketch.layoutOnLine(sketch, ON_LINE), sketch.shapes, behavior);
};

/** drawFixed returns a body of kind, which keeps one size. */
export const drawFixed = (
  kind: FixedKindName,
  behavior: Behavior,
): schematic.symbol.Spec => {
  const sketch = FIXED[kind]();
  return build(Sketch.layout(sketch), sketch.shapes, behavior);
};
