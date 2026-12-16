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
import { Part } from "@/schematic/node/common/part";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = Sketch.Point;

const { WALL } = Tube;
/** FACE is the thickness of one ring of a flange pair, a third of the pair. */
const FACE = Part.FLANGE / 3;
/**
 * SCALE is the size an agitator draws the board's agitator at. The board draws it for
 * a vessel 140 px wide, and an agitator's box is half that, the box agitators had
 * before this family. Its strokes keep their width on the page, and its flange fits
 * its pipe on the page.
 */
const SCALE = 0.5;
/** SHAFT is the width of an agitator's shaft on the page. */
const SHAFT = 1.5;
/** THICK is the thickness of a blade, seen while it points at the viewer. */
const THICK = 1.6;
/** ARM is the width on the page of the bars of an anchor, a gate, and a ribbon. */
const ARM = 2;
/** HALO is the width on the page of the edge in the ground that keeps a blade in
 * front apart from what is behind it. */
const HALO = 1;
/** BACK is the strength of a part while it is behind the shaft. */
const BACK = 0.65;
/**
 * NECK is how far the flange of a mount stands above the middle of its vessel's wall on
 * the board, so the impellers sit at their depths when a short pipe joins the mount to
 * the vessel.
 */
const NECK = 8.25;
/** BASE is where the drive's stool stands on the board, just inside the outer face of
 * the flange. */
const BASE = (-Part.FLANGE + 0.75) / SCALE;
/** MARGIN is the room around a drawing for half its widest stroke, on the page. */
const MARGIN = 2;

/** STEM is the strength of a shaft in the impeller's gray at rest, so the shaft reads
 * on a liquid in both themes and stays dimmer than its impeller. */
const STEM = 0.8;

/** IMPELLER marks the filled parts of an impeller, lit while it runs. */
const IMPELLER = "pluto-agitator__impeller";
/** ARMS marks the stroked parts of an impeller, lit while it runs. */
const ARMS = "pluto-agitator__arms";
/** CASING marks the inside of a mixer's casing, which fills while it runs. */
const CASING = "pluto-agitator__casing";
/** ROTOR marks a mixer's rotor, lit while it runs. */
const ROTOR = "pluto-agitator__rotor";

const n = (v: number): number => Math.round(v * 100) / 100;
const xy = ([x, y]: Point): string => `${n(x)} ${n(y)}`;
const rad = (d: number): number => (d * Math.PI) / 180;
const TAU = 2 * Math.PI;

/** polyline is a path through pts. */
const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

const union = (a: Sketch.Box, b: Sketch.Box): Sketch.Box => ({
  x0: Math.min(a.x0, b.x0),
  x1: Math.max(a.x1, b.x1),
  y0: Math.min(a.y0, b.y0),
  y1: Math.max(a.y1, b.y1),
});

const boxOf = (pts: Point[], pad: number): Sketch.Box => ({
  x0: Math.min(...pts.map(([x]) => x)) - pad,
  x1: Math.max(...pts.map(([x]) => x)) + pad,
  y0: Math.min(...pts.map(([, y]) => y)) - pad,
  y1: Math.max(...pts.map(([, y]) => y)) + pad,
});

/**
 * Vessel is the vessel that an agitator is drawn for: a tank that stands on dished
 * heads, filled to level. An agitator sizes its impellers to it, as the board does, and
 * a person scales the agitator to the vessel it stands on.
 */
interface Vessel {
  w: number;
  h: number;
  level: number;
}

/** LEVEL is how full the vessel an agitator is drawn for stands, as on the board. */
const LEVEL = 0.72;
/** STIRRED is how many times taller than wide the board draws a vessel with one
 * impeller, and TALL a vessel with two. */
const STIRRED = 180 / 140;
const TALL = 210 / 120;

/** Wall is the inside of a vessel's wall around a hub, in the hub's frame. */
interface Wall {
  /** a is the inside radius of the straight side. */
  a: number;
  /** dome is the depth of the bottom head. */
  dome: number;
  /** knee is how far below the hub the straight side meets the bottom head. */
  knee: number;
}

/** inside is the inside radius of a vessel's straight side. */
const inside = (v: Vessel): number => v.w / 2 - WALL / 2;

/** depth is how far below the top of vessel v's head a hub sits, at share at of the
 * liquid's depth above the bottom. */
const depth = (v: Vessel, at: number): number => v.h - at * v.level * v.h;

/** wallAt returns the inside of vessel v's wall around a hub at depth y. */
const wallAt = (v: Vessel, y: number): Wall => {
  const dome = v.w / 4;
  return { a: inside(v), dome, knee: v.h - dome - y };
};

/**
 * Drawn is an impeller drawn around its hub at y: what lies behind the shaft, what
 * sits on it, and what lies in front, with how far down the shaft runs to hold it and
 * the box around it.
 */
interface Drawn {
  back: string;
  middle: string;
  front: string;
  stem: number;
  box: Sketch.Box;
}

/** Blades sets the blades of an impeller of n blades from radius r0 to r1, each with a
 * chord set at pitch degrees from level at r0 and at r1, where 90 is upright. */
interface Blades {
  n: number;
  r0: number;
  r1: number;
  chord: number;
  pitch: [number, number];
  /** leaf narrows a blade at its root and rounds its tip, as a propeller's is. */
  leaf?: boolean;
  /** stagger lifts every other blade by it, and drops the rest. */
  stagger?: number;
}

/** Hub is what holds the blades on the shaft: a disc of a radius and a hub. */
interface Hub {
  disc?: number;
  hub?: [w: number, h: number];
  /** halo edges each blade in front in the ground. */
  halo?: boolean;
}

/** PHASE is the turn, in degrees, at which every impeller stands. */
const PHASE = 24;

/** hull returns the convex hull of pts. */
const hull = (pts: Point[]): Point[] => {
  const sorted = pts.toSorted((p, q) => p[0] - q[0] || p[1] - q[1]);
  const cross = (o: Point, a: Point, b: Point): number =>
    (a[0] - o[0]) * (b[1] - o[1]) - (a[1] - o[1]) * (b[0] - o[0]);
  const half = (list: Point[]): Point[] => {
    const out: Point[] = [];
    for (const p of list) {
      while (out.length >= 2 && cross(out[out.length - 2], out[out.length - 1], p) <= 0)
        out.pop();
      out.push(p);
    }
    return out.slice(0, -1);
  };
  return [...half(sorted), ...half(sorted.toReversed())];
};

/** leaf is the chord of a propeller's blade at t along its length: wide past its root,
 * round at its tip. */
const leaf = (t: number): number =>
  Math.sqrt(Math.max(0, 1 - ((t - 0.42) / 0.58) ** 2));

/**
 * blade returns the outline of blade k of s around a hub at y, turned to b radians and
 * seen from the side, and whether it is in front of the shaft.
 */
const blade = (
  s: Blades,
  b: number,
  k: number,
  y: number,
): { pts: Point[]; front: boolean } => {
  const count = s.leaf === true ? 12 : 2;
  const lift = y + (s.stagger == null ? 0 : k % 2 === 1 ? s.stagger : -s.stagger);
  const [sb, cb] = [Math.sin(b), Math.cos(b)];
  const th = (Math.abs(sb) * THICK) / 2 + 0.3;
  const pts: Point[] = [];
  for (let i = 0; i < count; i++) {
    const t = i / (count - 1);
    const r = s.r0 + (s.r1 - s.r0) * t;
    const c = (s.chord * (s.leaf === true ? leaf(t) : 1)) / 2;
    const p = rad(s.pitch[0] + (s.pitch[1] - s.pitch[0]) * t);
    for (const side of [-1, 1]) {
      const x = r * cb - side * c * Math.cos(p) * sb;
      const at = lift - side * c * Math.sin(p);
      pts.push([x - th, at], [x + th, at]);
    }
  }
  return { pts: hull(pts), front: sb > 0 };
};

/** ink fills d as a part of an impeller. */
const ink = (d: string, extra: string = ""): string =>
  d === "" ? "" : Sketch.fill(d, Sketch.REST, IMPELLER, extra);

/** edged fills d as a blade in front of the shaft, over an edge in the ground. */
const edged = (d: string): string =>
  `<path class="${IMPELLER}" d="${d}" fill="${Sketch.REST}" ` +
  `stroke="${Sketch.GROUND}" stroke-width="${HALO}" stroke-linejoin="round" ` +
  `paint-order="stroke" />`;

/**
 * blades draws an impeller of s.n blades on a hub at y, with a disc when it has one.
 * The blades behind the shaft draw dim in one shape. Each blade in front draws alone,
 * edged in the ground so that blades in front stay apart, unless halo is false.
 */
const blades = (
  s: Blades,
  y: number,
  { disc = 0, hub = [5, 7], halo = true }: Hub = {},
): Drawn => {
  const all = Array.from({ length: s.n }, (_, k) =>
    blade(s, rad(PHASE + (k * 360) / s.n), k, y),
  );
  const d = (pts: Point[]): string => `${polyline(pts)}Z`;
  const back = all.filter((b) => !b.front).map((b) => d(b.pts));
  const front = all.filter((b) => b.front).map((b) => d(b.pts));
  const middle =
    (disc > 0 ? Sketch.rounded(0, y, 2 * disc, 2.4, 1.2) : "") +
    Sketch.rounded(0, y, hub[0], hub[1], 1);
  const box = union(
    boxOf(
      all.flatMap((b) => b.pts),
      halo ? HALO / 2 : 0,
    ),
    { x0: -disc, x1: disc, y0: y - hub[1] / 2, y1: y + hub[1] / 2 },
  );
  return {
    back: ink(back.join(""), ` fill-opacity="${BACK}"`),
    middle: ink(middle),
    front: halo ? front.map(edged).join("") : ink(front.join("")),
    stem: y + hub[1] / 2,
    box,
  };
};

/** bar strokes d as a bar of an impeller, dim when it is behind the shaft. */
const bar = (d: string, behind: boolean, extra: string = ""): string =>
  Sketch.stroke(d, Sketch.REST, ARM, {
    className: ARMS,
    extra: `${behind ? ` stroke-opacity="${BACK}"` : ""}${extra}`,
  });

/** profile is the inside of wall w, gap in from it, in the hub's frame: the straight
 * side down to the knee, then the bottom head to its middle. */
const profile = ({ a, dome, knee }: Wall, gap: number) => ({
  side: a - gap,
  head: `V${n(knee)}A${n(a - gap)} ${n(dome - gap)} 0 0 1 0 ${n(knee + dome - gap)}`,
});

/** GAP is how far an anchor or a gate sweeps in from the wall. */
const GAP = 5;
const RIBBON_GAP = 7;

/**
 * frame draws an anchor or a gate as two arms in the plane of the shaft, from a hub at
 * y, turned to PHASE. Each arm narrows toward the shaft as it turns, and the arm behind
 * draws dim.
 */
const frame = (arm: string, w: Wall, y: number, stem: number): Drawn => {
  const k = Math.cos(rad(PHASE));
  const placed = (side: number): string =>
    ` transform="translate(0 ${n(y)}) scale(${n(side * k * 1e4) / 1e4} 1)"`;
  const reach = (w.a - GAP) * k + ARM / 2;
  return {
    back: bar(arm, true, placed(-1)),
    middle: ink(Sketch.rounded(0, y, 6, 8, 1)),
    front: bar(arm, false, placed(1)),
    stem: y + stem,
    box: {
      x0: -reach,
      x1: reach,
      y0: y - 4,
      y1: y + w.knee + w.dome - GAP + ARM / 2,
    },
  };
};

/** anchor sweeps close to the wall and the bottom head, with its arms joined at the
 * hub. */
const anchor = (w: Wall, y: number): Drawn => {
  const { side, head } = profile(w, GAP);
  return frame(`M0 0H${n(side)}${head}`, w, y, 4);
};

/** gate is an anchor with two cross beams and a post between them on each side. The
 * shaft runs down to the lower beam. */
const gate = (w: Wall, y: number): Drawn => {
  const { side, head } = profile(w, GAP);
  const [y1, y2] = [w.knee * 0.36, w.knee * 0.72];
  const post = side * 0.48;
  return frame(
    `M0 0H${n(side)}${head}M0 ${n(y1)}H${n(side)}M0 ${n(y2)}H${n(side)}` +
      `M${n(post)} 0V${n(y2)}`,
    w,
    y,
    y2,
  );
};

/**
 * ribbon draws two helical ribbons close to the wall, from a hub at y down to near the
 * knee, turned to PHASE. The runs behind the shaft draw dim, and the runs in front draw
 * over an edge in the ground. A spoke at each end joins the ribbons to the shaft.
 */
const ribbon = (w: Wall, y: number): Drawn => {
  const [R, bottom, turns] = [w.a - RIBBON_GAP, w.knee - 4, 1.25];
  const end = TAU * turns;
  const count = Math.ceil(turns * 48);
  const runs: Record<"front" | "back", Point[][]> = { front: [], back: [] };
  for (let k = 0; k < 2; k++) {
    const phi = rad(PHASE) + k * Math.PI;
    let run: Point[] | null = null;
    let side: boolean | null = null;
    for (let i = 0; i <= count; i++) {
      const t = (end * i) / count;
      const pt: Point = [R * Math.cos(t + phi), y + bottom - (bottom * i) / count];
      const front = Math.sin(t + phi) > 0;
      if (front !== side) {
        const next: Point[] = run == null ? [] : [run[run.length - 1]];
        run?.push(pt);
        run = next;
        runs[front ? "front" : "back"].push(run);
        side = front;
      }
      run?.push(pt);
    }
  }
  const spokes = [
    [0, y + bottom],
    [end, y],
  ]
    .map(([t, at]) => {
      const x = R * Math.cos(t + rad(PHASE));
      return `M${n(-x)} ${n(at)}H${n(x)}`;
    })
    .join("");
  const d = (list: Point[][]): string => list.map(polyline).join("");
  const front = d(runs.front);
  return {
    back: bar(d(runs.back), true),
    middle:
      Sketch.stroke(spokes, Sketch.REST, 2, { className: ARMS }) +
      Sketch.stroke(front, Sketch.GROUND, ARM + 2),
    front: bar(front, false),
    stem: y + bottom,
    box: { x0: -R - ARM, x1: R + ARM, y0: y - ARM, y1: y + bottom + ARM },
  };
};

/** propeller is three leaf blades with a twist, out to radius R. */
const propeller = (R: number): Blades => ({
  n: 3,
  r0: 2.5,
  r1: R,
  chord: 0.62 * R,
  pitch: [58, 28],
  leaf: true,
});

/** An impeller keeps the depth of its hub and the original profile of the vessel
 * bottom when its diameter changes. */
interface Kind {
  at: number;
  radius: (v: Vessel) => number;
  height?: (v: Vessel, depth: number) => number;
  draw: (v: Vessel, y: number, depth: number, radius: number, height?: number) => Drawn;
}

const bladed = (
  at: number,
  share: number,
  shape: (radius: number) => Blades,
  hub?: (radius: number) => Hub,
): Kind => ({
  at,
  radius: (v) => share * inside(v),
  height: (v) => shape(share * inside(v)).chord,
  draw: (v, y, _, radius, height) => {
    const blade = shape(radius);
    // Widen blades along the radius, keeping the hub and blade height unchanged.
    blade.chord = height ?? shape(share * inside(v)).chord;
    return blades(blade, y, hub?.(radius));
  },
});

const swept = (
  at: number,
  gap: number,
  draw: (wall: Wall, y: number) => Drawn,
): Kind => ({
  at,
  radius: (v) => inside(v) - gap,
  height: (v, depth) => {
    const { knee, dome } = wallAt(v, depth);
    return gap === RIBBON_GAP ? knee - 4 : knee + dome - gap;
  },
  draw: (v, y, depth, radius, height) => {
    const wall = { ...wallAt(v, depth), a: radius + gap };
    if (height == null) return draw(wall, y);
    if (gap === RIBBON_GAP) wall.knee = height + 4;
    else {
      // Keep the bend until the blade is too short for the straight sides.
      wall.dome = Math.min(wall.dome, gap + height / 2);
      wall.knee = height - (wall.dome - gap);
    }
    return draw(wall, y);
  },
});

const KINDS = {
  pitched: bladed(0.32, 0.4, (R) => ({
    n: 4,
    r0: 3,
    r1: R,
    chord: 0.4 * R,
    pitch: [45, 45],
  })),
  propeller: bladed(0.3, 0.33, propeller),
  flat: bladed(
    0.3,
    0.36,
    (R) => ({ n: 6, r0: 0.5 * R, r1: R, chord: 0.4 * R, pitch: [90, 90] }),
    (R) => ({ disc: 0.75 * R }),
  ),
  paddle: bladed(0.3, 0.6, (R) => ({
    n: 2,
    r0: 3,
    r1: R,
    chord: 0.24 * R,
    pitch: [90, 90],
  })),
  sawtooth: bladed(
    0.28,
    0.36,
    (R) => ({ n: 10, r0: 0.84 * R, r1: R, chord: 3, pitch: [90, 90], stagger: 2.4 }),
    (R) => ({ disc: R, hub: [5, 6], halo: false }),
  ),
  anchor: swept(0.7, GAP, anchor),
  gate: swept(0.72, GAP, gate),
  ribbon: swept(0.88, RIBBON_GAP, ribbon),
} as const;

/** ImpellerName names a kind of impeller. */
type ImpellerName = keyof typeof KINDS;

/**
 * flange draws the flange pair of a mount on a pipe of half width half, from the face
 * where its pipe meets it at 0 up to its outer face: the ring on the pipe, a seam in
 * the ground, and the cover that the drive stands on. The rings take the node's color.
 */
const flange = (half: number): string => {
  const w = 2 * (half + Part.OUT);
  const ring = (y0: number): string => Sketch.rounded(0, y0 - FACE / 2, w, FACE, 0.75);
  return (
    Sketch.fill(ring(0) + ring(-2 * FACE), Sketch.COLOR, Custom.SOLID) +
    Sketch.fill(Sketch.rounded(0, -1.5 * FACE, w, FACE, 0), Sketch.GROUND)
  );
};

/** WINDOW is the window in the stool where the shaft shows, from y0 to y1 above the
 * stool's base. */
const WINDOW: [number, number] = [-11, -3];

/** HEIGHT is how far the drive stands above its base. */
const HEIGHT = 54;

/**
 * drive draws the drive up from its base at y: the stool with its window, the gearbox,
 * and the motor with its ribs and its fan cowl, in solid steel.
 */
const drive = (y: number): string => {
  const plate = (x: number, top: number, w: number, h: number, r: number) =>
    Sketch.plate(x, y + top, w, h, r);
  const ribs = [-5, -1.7, 1.7, 5]
    .map((x) => `M${x} ${n(y - 46.5)}V${n(y - 29.5)}`)
    .join("");
  return (
    Sketch.paint(
      Sketch.STEEL,
      plate(-7, -14, 14, 14, 1),
      plate(-14, -27, 28, 13, 2),
      plate(-9, -49, 18, 22, 2),
      plate(-7, -HEIGHT, 14, 5, 2),
    ) +
    Sketch.fill(
      Sketch.rounded(0, y + (WINDOW[0] + WINDOW[1]) / 2, 8, 8, 1),
      Sketch.GROUND,
    ) +
    Sketch.stroke(ribs, Sketch.STEEL.edge, 1, { cap: "butt" })
  );
};

/** Impeller places an impeller on the shaft at its share of the liquid's depth. */
interface Impeller {
  kind: ImpellerName;
  at?: number;
}

/**
 * Mount is an agitator on a vessel's nozzle: its impellers, from the top down. A side
 * mount sets its propeller's radius and how far past the wall its hub sits instead.
 */
interface Mount {
  impellers: Impeller[];
  /** tall is how many times taller than wide the board draws the mount's vessel. */
  tall?: number;
  side?: { R: number; reach: number };
}

/** Room is the room an agitator's impellers take: the width of its box, and how far
 * the box reaches below its handle. */
interface Room {
  width: number;
  depth: number;
}

interface HubPosition {
  y: number;
  radius: number;
  height?: number;
  centered?: boolean;
  draw: (y: number, radius: number, height?: number) => Drawn;
}

const centeredBlade = (kind: ImpellerName): boolean =>
  kind === "paddle" || kind === "flat";

const adjustable = (kind: ImpellerName): boolean =>
  centeredBlade(kind) || kind === "anchor" || kind === "gate" || kind === "ribbon";

export const hasBladeHeight = (kind: KindName): boolean => {
  if (kind === "rotorStator") return false;
  const { impellers } = MOUNTS[kind];
  return impellers.length === 1 && adjustable(impellers[0].kind);
};

const hubsOf = (impellers: Impeller[], v: Vessel): HubPosition[] =>
  impellers.map(({ kind, at }) => {
    const k = KINDS[kind];
    const d = depth(v, at ?? k.at);
    return {
      y: NECK + d,
      radius: k.radius(v),
      height: impellers.length === 1 && adjustable(kind) ? k.height?.(v, d) : undefined,
      centered: centeredBlade(kind),
      draw: (y, r, h) => k.draw(v, y, d, r, h),
    };
  });

/**
 * vesselFor returns the vessel, of the board's proportion tall, whose impellers reach
 * down to the bottom of room on the page, at most as wide as room. The lowest point of
 * the impellers moves down nearly evenly as the vessel grows, so a few secant steps
 * find its height.
 */
const vesselFor = (impellers: Impeller[], tall: number, room: Room): Vessel => {
  const vessel = (h: number): Vessel => ({
    w: Math.min(room.width / SCALE, h / tall),
    h,
    level: LEVEL,
  });
  const bottom = (room.depth - MARGIN) / SCALE;
  const miss = (h: number): number =>
    Math.max(
      ...hubsOf(impellers, vessel(h)).map((hub) => hub.draw(hub.y, hub.radius).box.y1),
    ) - bottom;
  let [h0, h1] = [100, 200];
  let [m0, m1] = [miss(h0), miss(h1)];
  for (let i = 0; i < 8 && Math.abs(m1) > 0.01; i++) {
    const h = h1 - (m1 * (h1 - h0)) / (m1 - m0);
    [h0, m0, h1, m1] = [h1, m1, h, miss(h)];
  }
  return vessel(h1);
};

const positions = (
  { impellers, tall = STIRRED, side }: Mount,
  room: Room,
): HubPosition[] => {
  if (side == null) return hubsOf(impellers, vesselFor(impellers, tall, room));
  return [
    {
      y: NECK + side.reach,
      radius: side.R,
      draw: (y, radius) => blades({ ...propeller(side.R), r1: radius }, y),
    },
  ];
};

const HUB_CLEARANCE = 10;
const MIN_DIAMETER = 8;
const MAX_LENGTH = 10000;

interface Lengths {
  shaft: number;
  diameter: number;
  blade?: { height: number; centered: boolean; min: number; max: number };
  spacing: number;
}

const lengthsOf = (
  hubs: HubPosition[],
  config?: schematic.SymbolNodeConfig,
): Lengths => {
  const bottom = hubs[hubs.length - 1];
  const spacing =
    hubs.length === 1
      ? 0
      : Math.min(
          MAX_LENGTH - HUB_CLEARANCE,
          Math.max(
            HUB_CLEARANCE,
            config?.impellerSpacing ?? (bottom.y - hubs[0].y) * SCALE,
          ),
        );
  const shaft = Math.max(
    spacing + HUB_CLEARANCE,
    config?.shaftLength ?? bottom.y * SCALE,
  );
  const centered = bottom.centered === true;
  const min = centered ? 1 : 8;
  const max = centered ? Math.min(MAX_LENGTH, 2 * (shaft - 4)) : MAX_LENGTH;
  return {
    shaft,
    blade:
      bottom.height == null
        ? undefined
        : {
            centered,
            min,
            max,
            height: Math.max(
              min,
              Math.min(max, config?.impellerHeight ?? bottom.height * SCALE),
            ),
          },
    diameter: Math.max(
      MIN_DIAMETER,
      config?.impellerDiameter ?? 2 * bottom.radius * SCALE,
    ),
    spacing,
  };
};

/** The shaft runs from the flange to the last hub. Spacing moves the upper hub. */
const grips = (
  box: Box,
  side: boolean,
  { shaft, diameter, spacing, blade }: Lengths,
): Custom.Dimension[] => {
  const x = box.dimensions.width * box.at.x;
  const y = box.dimensions.height * box.at.y;
  const at = (along: number, across = 0) =>
    side ? { x: x + along, y: y + across } : { x: x + across, y: y + along };
  const descriptors: Custom.Dimension[] = [
    {
      key: "shaftLength",
      label: "Shaft length",
      value: shaft,
      min: spacing + HUB_CLEARANCE,
      max: MAX_LENGTH,
      at: at(shaft),
      axis: side ? "x" : "y",
      multiplier: 1,
    },
    {
      key: "impellerDiameter",
      label: "Impeller diameter",
      value: diameter,
      min: MIN_DIAMETER,
      max: MAX_LENGTH,
      at: at(shaft, diameter / 2),
      axis: side ? "y" : "x",
      multiplier: 2,
    },
  ];
  if (blade != null) {
    const multiplier = blade.centered ? 2 : 1;
    descriptors.push({
      key: "impellerHeight",
      label: "Blade height",
      value: blade.height,
      min: blade.min,
      max: blade.max,
      at: at(shaft + blade.height / multiplier, blade.centered ? -diameter * 0.35 : 0),
      axis: "y",
      multiplier,
    });
  }
  if (spacing > 0)
    descriptors.push({
      key: "impellerSpacing",
      label: "Impeller spacing",
      value: spacing,
      min: HUB_CLEARANCE,
      max: shaft - HUB_CLEARANCE,
      at: at(shaft - spacing),
      axis: "y",
      multiplier: -1,
    });
  return descriptors;
};

const mount = (
  hubs: HubPosition[],
  half: number,
  { shaft, diameter, spacing, blade }: Lengths,
): Sketch.Sketch => {
  const last = hubs.length - 1;
  const drawn = hubs.map((hub, i) =>
    hub.draw(
      (shaft - (i === last ? 0 : spacing)) / SCALE,
      hub.radius * (diameter / (2 * hubs[last].radius * SCALE)),
      blade == null ? undefined : blade.height / SCALE,
    ),
  );
  const deepest = Math.max(...drawn.map((d) => d.stem));
  const stem = `M0 ${n(BASE + WINDOW[0])}V${n(BASE + WINDOW[1])}M0 0V${n(deepest)}`;
  const ring = half + Part.OUT;
  const box = drawn
    .map((d) => d.box)
    .reduce(union, { x0: -14, x1: 14, y0: BASE - HEIGHT, y1: 0 });
  const drawing =
    drawn.map((d) => d.back).join("") +
    drive(BASE) +
    Sketch.stroke(stem, Sketch.REST, SHAFT, {
      cap: "butt",
      extra: ` stroke-opacity="${STEM}"`,
    }) +
    drawn.map((d) => d.middle + d.front).join("");
  return {
    shapes: flange(half) + Sketch.group(` transform="scale(${SCALE})"`, drawing),
    x0: Math.min(box.x0 * SCALE, -ring) - MARGIN,
    x1: Math.max(box.x1 * SCALE, ring) + MARGIN,
    y0: box.y0 * SCALE - MARGIN,
    y1: box.y1 * SCALE + MARGIN,
    handles: [["4", "bottom", [0, 0]]],
  };
};

/**
 * sideways turns a mount a quarter turn, so it enters its vessel from the left: the
 * drive stands outside to the left, and the shaft runs right into the vessel.
 */
const sideways = ({ shapes, x0, x1, y0, y1 }: Sketch.Sketch): Sketch.Sketch => ({
  shapes: Sketch.group(' transform="rotate(-90)"', shapes),
  x0: y0,
  x1: y1,
  y0: -x1,
  y1: -x0,
  handles: [["4", "right", [0, 0]]],
});

/** MOUNTS are the agitators that stand on a vessel's nozzle, by kind. */
const MOUNTS = {
  pitched: { impellers: [{ kind: "pitched" }] },
  propeller: { impellers: [{ kind: "propeller" }] },
  flat: { impellers: [{ kind: "flat" }] },
  paddle: { impellers: [{ kind: "paddle" }] },
  gate: { impellers: [{ kind: "gate" }] },
  anchor: { impellers: [{ kind: "anchor" }] },
  ribbon: { impellers: [{ kind: "ribbon" }] },
  sawtooth: { impellers: [{ kind: "sawtooth" }] },
  two: {
    tall: TALL,
    impellers: [
      { kind: "pitched", at: 0.62 },
      { kind: "flat", at: 0.2 },
    ],
  },
  side: { impellers: [], side: { R: 18, reach: 36 } },
} as const satisfies Record<string, Mount>;

/** MountName names a kind of agitator that stands on a vessel's nozzle. */
type MountName = keyof typeof MOUNTS;

/** SIZE is how much larger than its lines a mixer draws, as a pump does. */
const SIZE = 1.1;
/** CASE is the radius of a mixer's round casing. */
const CASE = 17 * SIZE;
/** CASING_FILL is how strong a running mixer fills its casing, as a pump does. */
const CASING_FILL = 0.4;

/** teeth are count spokes from radius r0 out to r1, the first along x. */
const teeth = (count: number, r0: number, r1: number): string =>
  Array.from({ length: count }, (_, k) => {
    const t = (k * TAU) / count;
    const [c, s] = [Math.cos(t), Math.sin(t)];
    return `M${n(r0 * c)} ${n(r0 * s)}L${n(r1 * c)} ${n(r1 * s)}`;
  }).join("");

/** circle is a circle of radius r around the origin. */
const circle = (r: number): string =>
  `M${n(-r)} 0A${n(r)} ${n(r)} 0 1 0 ${n(r)} 0A${n(r)} ${n(r)} 0 1 0 ${n(-r)} 0Z`;

/**
 * rotorStator draws an inline rotor and stator with its two ports: a round
 * casing that the pipe swells into, a ring of fixed teeth inside it, and a toothed
 * rotor on a hub. The casing fills and the rotor is lit while it runs, as a pump's are.
 */
const rotorStator = (width: Sketch.Width): Sketch.Sketch => {
  const casing = Sketch.open(Sketch.capsulePoints(0, 0, 2 * CASE, 2 * CASE), [
    { side: "left", at: 0, ...Sketch.fit(width("1"), Tube.DEFAULT_WIDTH) },
    { side: "right", at: 0, ...Sketch.fit(width("2"), Tube.DEFAULT_WIDTH) },
  ]);
  // The state's color strokes the casing and the teeth, so their strokes name no color.
  const plain = (d: string, w: number, cap = "round"): string =>
    `<path d="${d}" fill="none" stroke-width="${n(w)}" stroke-linecap="${cap}" ` +
    `stroke-linejoin="round" />`;
  const tint =
    `<path class="${CASING}" d="${casing.outline}" fill-opacity="${CASING_FILL}" ` +
    `stroke="none" />`;
  const r = (v: number): number => v * SIZE;
  const [left, right] = casing.ports;
  return {
    shapes:
      Sketch.fill(casing.outline, Sketch.GROUND) +
      tint +
      plain(casing.walls, WALL, "butt") +
      plain(circle(r(12.6)) + teeth(16, r(9.6), r(12.6)), r(1.4)) +
      Sketch.group(
        ` class="${ROTOR}"`,
        plain(teeth(8, r(3), r(8.2)), r(1.6)) +
          plain(circle(r(3)), r(1.4)) +
          plain("M0 0h0.01", r(2.4)),
      ),
    x0: left[0] - 1,
    x1: right[0] + 1,
    y0: -CASE - 1,
    y1: CASE + 1,
    handles: [
      ["1", "left", left],
      ["2", "right", right],
    ],
  };
};

const ACTIVE = "active";
const RUNNING: schematic.symbol.Condition = {
  type: "equals",
  state: ACTIVE,
  values: [1],
};

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of an agitator whose drawing is shapes. Its
 * flange takes the node's color, and its impeller is lit while it runs.
 */
const looksOf = (shapes: string): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts = [part("solid", "Flange", Custom.SOLID)];
  const looks: schematic.symbol.Look[] = [
    { key: "solid", part: "solid", fill: Custom.NODE },
  ];
  if (shapes.includes(IMPELLER)) {
    parts.push(part("impeller", "Impeller", IMPELLER));
    looks.push({ key: "impeller", part: "impeller", when: RUNNING, fill: Custom.LIT });
  }
  if (shapes.includes(ARMS)) {
    parts.push(part("arms", "Arms", ARMS));
    looks.push({ key: "arms", part: "arms", when: RUNNING, stroke: Custom.LIT });
  }
  return { parts, looks };
};

/** MIXER gives a mixer the parts and looks of a pump: walls in the color of its state,
 * and a casing that fills and a rotor that is lit while it runs. */
const MIXER: Pick<schematic.symbol.Spec, "parts" | "looks"> = {
  parts: [part("casing", "Casing", CASING), part("rotor", "Rotor", ROTOR)],
  looks: [
    Custom.STROKE_LOOK,
    Custom.createFillLook(1, "casing"),
    { key: "running", part: "rotor", when: RUNNING, stroke: Custom.LIT },
  ],
};

/** KindName names a kind of agitator or mixer. */
export type KindName = MountName | "rotorStator";

/** round lays out a sketch whose box and handles round alike, so a handle on the edge
 * of the box stays on it. */
const round = (s: Sketch.Sketch): Sketch.Layout =>
  Sketch.layout({
    ...s,
    x0: n(s.x0),
    x1: n(s.x1),
    y0: n(s.y0),
    y1: n(s.y1),
    handles: (s.handles ?? []).map(([key, side, p]) => [key, side, [n(p[0]), n(p[1])]]),
  });

/** KEPT is how many drawings each agitator keeps. */
const KEPT = 32;

/** Box is the box that an agitator or a mixer keeps, in pixels, and where its handle
 * sits in that box, as a share of its size. */
export interface Box {
  dimensions: { width: number; height: number };
  at: { x: number; y: number };
}

/** A drawing keeps the saved frame. Its flange stays on the nozzle as the drawing
 * grows or shrinks around it. */
export const sized = (kind: KindName, box: Box): Custom.Sized => {
  if (kind === "rotorStator")
    return Sketch.sized(
      rotorStator,
      (layout) => Sketch.createBuiltin(layout, { family: "pump", ...MIXER }),
      { dimensions: box.dimensions },
    );
  const { width, height } = box.dimensions;
  const room = { width, depth: height * (1 - box.at.y) };
  const hubs = positions(MOUNTS[kind], room);
  const drawn = new Map<string, schematic.symbol.Spec>();
  const draw: Custom.Sized["draw"] = (tubes, scale = 1, config) => {
    const tube = Custom.widest(tubes) ?? Tube.DEFAULT_WIDTH;
    const half = n(tube / (2 * scale));
    const lengths = lengthsOf(hubs, config);
    const key = [
      half,
      lengths.shaft,
      lengths.diameter,
      lengths.spacing,
      lengths.blade?.height,
    ].join("/");
    let spec = drawn.get(key);
    if (spec == null) {
      const sketch = mount(hubs, half, lengths);
      const s = kind === "side" ? sideways(sketch) : sketch;
      const looks = looksOf(s.shapes);
      spec = Sketch.createBuiltin(round(s), { family: "pump", ...looks });
      for (const old of drawn.keys()) {
        if (drawn.size < KEPT) break;
        drawn.delete(old);
      }
      drawn.set(key, spec);
    }
    return spec;
  };
  return {
    frame: {
      dimensions: box.dimensions,
      anchor: box.at,
      mount: "4",
    },
    draw,
    dimensions: (config) => grips(box, kind === "side", lengthsOf(hubs, config)),
  };
};
