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

import { COIL_HEIGHT, COIL_MIN_SCALE, COIL_WIDTH } from "@/schematic/assembly/geometry";
import { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";
import { Tube } from "@/schematic/tube";

type Point = Sketch.Point;

const { WALL } = Tube;
/** LIQUID and GAS are how strongly a liquid and a gas tint the vessel that holds
 * them. */
const LIQUID = 0.3;
const GAS = 0.1;
/** BORE is how strongly a liquid tints a passage, as strongly as it tints the bore of a
 * pipe, so a passage runs on from its pipe with no seam. */
const BORE = 0.28;
/** FROST is how strongly ice whitens a cold surface. */
const FROST = 0.2;
/** BEND is the radius of the bends of a pipe as wide as the default. */
const BEND = 10;
/**
 * LAP is how far a passage that continues a pipe runs past its port. A pipe ends half a
 * pixel out of the port, so the passage draws over the end of its pipe with no seam.
 */
const LAP = 1;
/** HALF is half the length of a flange pair, from its seam to an outer face. */
const HALF = Part.FLANGE / 2;

/** LINE is the gray of a part that holds no medium, such as a core's frame. */
const LINE = "var(--pluto-gray-l8)";

/** WALL_CLASS marks the walls that hold a medium, and the other strokes in the node's
 * color. */
const WALL_CLASS = "pluto-exchanger__wall";
/** ROTOR marks the blades of a fan, which are lit while it runs. */
const ROTOR = "pluto-exchanger__rotor";

const n = (v: number): number => Math.round(v * 100) / 100;
const xy = ([x, y]: Point): string => `${n(x)} ${n(y)}`;
const Q = Math.PI / 2;

const polyline = (pts: Point[]): string =>
  pts.map((p, i) => `${i === 0 ? "M" : "L"}${xy(p)}`).join("");

const closed = (pts: Point[]): string => (pts.length === 0 ? "" : `${polyline(pts)}Z`);

/** F paints shapes in the steel in front. */
const F = (...shapes: Sketch.Shape[]): string => Sketch.paint(Sketch.STEEL, ...shapes);

/** walls strokes d in the node's color, w wide. extra holds more attributes, each with
 * a leading space. */
const walls = (
  d: string,
  w: number = WALL,
  cap: "round" | "butt" = "butt",
  extra: string = "",
): string =>
  d === ""
    ? ""
    : Sketch.stroke(d, Sketch.COLOR, w, { cap, className: WALL_CLASS, extra });

const ground = (d: string): string => (d === "" ? "" : Sketch.fill(d, Sketch.GROUND));

/** tint fills d in the node's color at opacity, as a medium fills what holds it. */
const tint = (d: string, opacity: number): string =>
  d === ""
    ? ""
    : Sketch.fill(d, Sketch.COLOR, Custom.SOLID, ` fill-opacity="${opacity}"`);

/** passage draws a passage w wide along d that a medium fills: its walls, the ground,
 * and the medium's tint at opacity. */
const passage = (
  d: string,
  w: number,
  opacity: number = BORE,
  cap: "round" | "butt" = "butt",
): string =>
  walls(d, w, cap) +
  Sketch.stroke(d, Sketch.GROUND, w - 2 * WALL, { cap }) +
  walls(d, w - 2 * WALL, cap, ` stroke-opacity="${opacity}"`);

/** flanges returns the rings and the seam of a flange pair centered at x, on a pipe
 * along x of half width a centered on y. */
const flanges = (x: number, a: number, y: number = 0): Part.Flange =>
  Part.flange(x - HALF, a, y);

/** Flanged draws flange pairs: the rings in the node's color, then their seams. */
const flanged = (pairs: Part.Flange[]): string =>
  pairs.length === 0
    ? ""
    : Sketch.fill(pairs.flatMap((f) => f.rings).join(""), Sketch.COLOR, Custom.SOLID) +
      Sketch.fill(pairs.map((f) => f.seam).join(""), Sketch.GROUND);

/** Nozzle is a pipe that leaves a vessel square to one side. */
interface Nozzle {
  side: location.Outer;
  /** at is where its axis crosses the side, along it. */
  at: number;
  /** reach is how far past the outline its walls run to its port: past its fillets
   * when absent. */
  reach?: number;
}

/** vessel cuts each nozzle into the closed outline pts, which runs clockwise, through
 * the fillets of a vessel's wall, as a tank's wall opens. */
const vessel = (pts: Point[], nozzles: Nozzle[] = []): Sketch.Opened =>
  Sketch.open(
    pts,
    nozzles.map((z) => ({ ...z, fillet: Sketch.VESSEL_FILLET })),
  );

/** below is the closed path of the part of v under the surface of its liquid at y. */
const below = (v: Sketch.Opened, y: number): string =>
  closed(Sketch.cut(v.points, "y", y));

/** surfaceOf is the height of the surface of a liquid that fills the share level of
 * a vessel from y0 to y1. */
const surfaceOf = (y0: number, y1: number, level: number): number =>
  y1 - level * (y1 - y0);

/** Exchanger is an exchanger drawn in pixels around its center, with its handles. */
interface Exchanger extends Sketch.Sketch {
  handles: Sketch.Handle[];
}

/** SHELL is the size of a shell and tube exchanger: its length and its diameter. */
const SHELL = { w: 240, h: 56 };
/** HEAD is the length of a shell and tube exchanger's channel head. */
const HEAD = 46;
/** TUBES are the offsets of a bundle's tubes from its axis, on each side. */
const TUBES = [6, 12, 18];
/** TUBE is the width of a tube of a bundle. */
const TUBE = 3;
/** BAFFLE is the width of a baffle, and BAFFLE_OPACITY its strength. */
const BAFFLE = 2;
const BAFFLE_OPACITY = 0.65;

/** bonnet is the outline of a dished head from x0 to its tube sheet at xt, clockwise,
 * for a vessel of height h. */
const bonnet = (x0: number, xt: number, h: number): Point[] => [
  ...Sketch.arcPoints([x0 + h / 4, 0], h / 4, h / 2, Q, 3 * Q),
  [xt, -h / 2],
  [xt, h / 2],
];

/** dished is the outline from a tube sheet at x0 to a dished end at x1, clockwise, for
 * a vessel of height h. */
const dished = (x0: number, x1: number, h: number): Point[] => [
  [x0, -h / 2],
  ...Sketch.arcPoints([x1 - h / 4, 0], h / 4, h / 2, -Q, Q),
  [x0, h / 2],
];

/** barrel is the outline of a straight barrel from x0 to x1, clockwise. */
const barrel = (x0: number, x1: number, h: number): Point[] => [
  [x0, -h / 2],
  [x1, -h / 2],
  [x1, h / 2],
  [x0, h / 2],
];

/**
 * baffles hang from a shell of height h between xa and xb, from its top and its bottom
 * by turns.
 */
const baffles = (xa: number, xb: number, h: number): string =>
  [1, 2, 3, 4]
    .map((k) => {
      const x = n(xa + ((xb - xa) * k) / 5);
      const [y0, y1] =
        k % 2 === 1 ? [-h / 2 + 1, h / 2 - 0.3 * h] : [h / 2 - 1, -h / 2 + 0.3 * h];
      return `M${x} ${n(y0)}V${n(y1)}`;
    })
    .join("");

/** Side names a side of a head that a nozzle leaves. */
type Side = "top" | "bottom";

/** ShellTube sets a shell and tube exchanger. */
interface ShellTube {
  /**
   * rear is the far end of the bundle: U tubes, a fixed tube sheet with a second head,
   * or a floating head inside the shell.
   */
  rear: "u" | "fixed" | "float";
  /** channel closes the front head with a bolted flat cover, not a dished bonnet. */
  channel?: boolean;
  /** feed and drain are where the shell's nozzles sit, from its middle. */
  feed: number;
  drain: number;
  /** cool and warm are the sides of the heads that the tube side's nozzles leave. */
  cool?: Side;
  warm?: Side;
  /** level is the share of the shell's height that condensate fills. Absent, liquid
   * fills the shell. */
  level?: number;
}

/** ShellTubeDrawn is a shell and tube exchanger, its ports, and the apex of each of its
 * ends. */
interface ShellTubeDrawn extends Sketch.Box {
  shapes: string;
  feed: Point;
  drain: Point;
  cool: Point;
  warm: Point;
  ends: [left: Point, right: Point];
}

/**
 * shellTube draws a shell and tube exchanger cut open, its front head on the left: a
 * channel head of the tube medium, a shell of the shell medium, flange rings where they
 * bolt together, and the bundle and its baffles inside the shell. The tube side enters
 * the front head cool and leaves warm, from the head of a fixed bundle at the far end.
 */
const shellTube = (
  {
    rear,
    channel = false,
    feed,
    drain,
    cool = "bottom",
    warm = "top",
    level,
  }: ShellTube,
  sizing: Sizing,
): ShellTubeDrawn => {
  const { w, h } = SHELL;
  const [x0, x1] = [-w / 2, w / 2];
  const xt = x0 + HEAD;
  const fixed = rear === "fixed";
  const xr = fixed ? x1 - HEAD : x1;
  const front = shellOf(
    channel ? barrel(x0 + 3, xt, h) : bonnet(x0, xt, h),
    fixed
      ? [{ side: cool, at: xt - 18 }]
      : [
          { side: cool, at: xt - 18 },
          { side: warm, at: xt - 18 },
        ],
    fixed ? portsOf(sizing, 1) : portsOf(sizing, 2, 1),
  );
  const shell = shellOf(
    fixed ? barrel(xt, xr, h) : dished(xt, x1, h),
    [
      { side: "top", at: feed },
      { side: "bottom", at: drain },
    ],
    portsOf(sizing, 3, fixed ? 2 : 4),
  );
  const back = fixed
    ? shellOf(dished(xr, x1, h), [{ side: warm, at: xr + 18 }], portsOf(sizing, 4))
    : null;
  const r = h / 2 + WALL / 2;
  const pairs = [flanges(xt, r)];
  if (fixed) pairs.push(flanges(xr, r));
  if (channel) pairs.push(flanges(x0 + 3, r));
  const xb =
    rear === "u" ? x1 - h / 4 - 22 : rear === "float" ? x1 - h / 4 - 18 : xr - 3;
  // Each pair of tubes turns inside the floating head, which hides the turn, so the
  // tubes end at the face of its flange.
  const cap = TUBES[TUBES.length - 1] + 3;
  const floating =
    rear === "float" ? `M${n(xb)} ${-cap}A12 ${cap} 0 0 1 ${n(xb)} ${cap}Z` : "";
  if (rear === "float") pairs.push(flanges(xb, cap));
  const straight = (to: number): string =>
    [...TUBES.map((o) => -o), ...TUBES].map((o) => `M${xt + 3} ${o}H${n(to)}`).join("");
  const tubes =
    rear === "u"
      ? TUBES.map(
          (o) => `M${xt + 3} ${o}H${n(xb)}A${o} ${o} 0 0 0 ${n(xb)} ${-o}H${xt + 3}`,
        ).join("")
      : straight(fixed ? xr - 3 : xb - HALF);
  const surface = level == null ? undefined : surfaceOf(-h / 2, h / 2, level);
  const heads = front.outline + (back?.outline ?? "");
  const partition = fixed ? "" : `M${channel ? x0 + 6 : x0 + 1} 0H${xt - 3}`;
  const [top, bottom] = [-h / 2 - Sketch.VESSEL_FILLET, h / 2 + Sketch.VESSEL_FILLET];
  return {
    shapes:
      ground(heads + shell.outline + floating) +
      tint(surface == null ? "" : shell.outline, GAS) +
      tint(
        heads + (surface == null ? shell.outline : below(shell, surface)) + floating,
        LIQUID,
      ) +
      walls(
        front.walls +
          shell.walls +
          (back?.walls ?? "") +
          floating +
          partition +
          (surface == null ? "" : Sketch.chord(shell.points, surface)),
      ) +
      flanged(pairs) +
      walls(
        baffles(xt + 3, xb, h),
        BAFFLE,
        "butt",
        ` stroke-opacity="${BAFFLE_OPACITY}"`,
      ) +
      walls(tubes, TUBE, "butt"),
    x0: x0 - WALL / 2,
    x1: x1 + WALL / 2,
    y0: top,
    y1: bottom,
    feed: shell.ports[0],
    drain: shell.ports[1],
    cool: front.ports[0],
    warm: fixed && back != null ? back.ports[0] : front.ports[1],
    ends: [
      [x0 - WALL / 2, 0],
      [x1 + WALL / 2, 0],
    ],
  };
};

/** mirror flips an exchanger left to right about its center: its drawing, and each
 * handle and its side. */
const mirror = (e: Exchanger): Exchanger => {
  const flip: Record<location.Outer, location.Outer> = {
    left: "right",
    right: "left",
    top: "top",
    bottom: "bottom",
  };
  return {
    shapes: Sketch.group(' transform="scale(-1 1)"', e.shapes),
    x0: -e.x1,
    x1: -e.x0,
    y0: e.y0,
    y1: e.y1,
    handles: e.handles.map(([key, side, [x, y]]) => [key, flip[side], [-x, y]]),
  };
};

/**
 * uTube draws a U tube exchanger with its head on the right, where the tubes of Pluto's
 * M exchanger met their pipes. Handles 1 and 2 leave the head's top and bottom, 3 and
 * 4 the shell's, and 5 the apex of the shell's far end, which has no nozzle.
 */
const uTube = (sizing: Sizing): Exchanger => {
  const s = shellTube({ rear: "u", feed: -40, drain: 50, level: 0.1 }, sizing);
  return mirror({
    ...s,
    handles: [
      ["1", "top", s.warm],
      ["2", "bottom", s.cool],
      ["3", "top", s.feed],
      ["4", "bottom", s.drain],
      ["5", "right", s.ends[1]],
    ],
  });
};

/**
 * fixedTubeSheet draws a fixed tube sheet exchanger, as Pluto's straight tube exchanger
 * placed its handles: 1 on the front head's top, 2 and 3 on the shell's bottom and
 * top, 4 on the rear head's bottom, and 5 and 6 at the apex of each head, which has no
 * nozzle.
 */
const fixedTubeSheet = (sizing: Sizing): Exchanger => {
  const s = shellTube(
    {
      rear: "fixed",
      feed: 60,
      drain: -60,
      cool: "top",
      warm: "bottom",
    },
    sizing,
  );
  return {
    ...s,
    handles: [
      ["1", "top", s.cool],
      ["2", "bottom", s.drain],
      ["3", "top", s.feed],
      ["4", "bottom", s.warm],
      ["5", "left", s.ends[0]],
      ["6", "right", s.ends[1]],
    ],
  };
};

/** floatingHead draws a floating head exchanger: a channel with a flat cover, and tubes
 * that turn in a head that floats inside the shell. */
const floatingHead = (sizing: Sizing): Exchanger => {
  const s = shellTube({ rear: "float", channel: true, feed: 60, drain: -50 }, sizing);
  return {
    ...s,
    handles: [
      ["1", "top", s.warm],
      ["2", "bottom", s.cool],
      ["3", "top", s.feed],
      ["4", "bottom", s.drain],
    ],
  };
};

/**
 * kettle draws a kettle reboiler: a U bundle in a shell that widens above it, so vapor
 * can leave the boiling liquid. A weir past the bundle holds the level over the tubes,
 * and the liquid past it stands lower. Steam enters the head on top and leaves as
 * condensate below, which fills its lower half.
 */
const kettle = (sizing: Sizing): Exchanger => {
  const [w, h, H] = [280, 56, 100];
  const [x0, x1] = [-w / 2, w / 2];
  const xt = x0 + HEAD;
  const yb = h / 2;
  const [yn, yt] = [yb - h, yb - H];
  const xb = x1 - H / 4 - 60;
  const xw = xb + TUBES[TUBES.length - 1] + 8;
  const surface = -h / 2 - 12;
  const low = yb - 11;
  // The shell's neck around the bundle widens along a taper to the body.
  const k0 = xt - 10;
  const [xa, xc] = [k0 + 36, k0 + 58];
  const dome = H / 4;
  const shell = shellOf(
    [
      [xt, yn],
      [xa, yn],
      [xc, yt],
      ...Sketch.arcPoints([x1 - dome, yb - H / 2], dome, H / 2, -Q, Q),
      [xt, yb],
    ],
    [
      { side: "bottom", at: xt + 18 },
      { side: "top", at: (xt + 48 + xw) / 2 },
      { side: "bottom", at: xw + 12 },
    ],
    portsOf(sizing, 4, 3, 5),
  );
  const head = shellOf(
    bonnet(x0, xt, h),
    [
      { side: "top", at: xt - 18 },
      { side: "bottom", at: xt - 18 },
    ],
    portsOf(sizing, 1, 2),
  );
  const before = Sketch.cut(shell.points, "x", xw, -1);
  const past = Sketch.cut(shell.points, "x", xw);
  const liquid =
    below(head, 0) +
    closed(Sketch.cut(before, "y", surface)) +
    closed(Sketch.cut(past, "y", low));
  const tubes = TUBES.map(
    (o) => `M${xt + 3} ${-o}H${n(xb)}A${o} ${o} 0 0 1 ${n(xb)} ${o}H${xt + 3}`,
  ).join("");
  const partition = `M${x0 + 1} 0H${xt - 3}`;
  return {
    shapes:
      ground(head.outline + shell.outline) +
      tint(head.outline + shell.outline, GAS) +
      tint(liquid, LIQUID) +
      walls(
        head.walls +
          shell.walls +
          partition +
          Sketch.chord(head.points, 0) +
          Sketch.chord(before, surface) +
          Sketch.chord(past, low),
      ) +
      walls(`M${xw} ${yb - 1}V${surface + 1}`, BAFFLE, "butt") +
      flanged([flanges(xt, h / 2 + WALL / 2)]) +
      walls(tubes, TUBE, "butt"),
    x0: x0 - WALL / 2,
    x1: x1 + WALL / 2,
    y0: shell.ports[1][1],
    y1: shell.ports[0][1],
    handles: [
      ["1", "top", head.ports[0]],
      ["2", "bottom", head.ports[1]],
      ["3", "top", shell.ports[1]],
      ["4", "bottom", shell.ports[0]],
      ["5", "bottom", shell.ports[2]],
    ],
  };
};

/** PLATE is a plate pack's passage: its width and the gap between passages. */
const PLATE = { w: 7, gap: 1.5 };
const PITCH = PLATE.w + PLATE.gap;

/** pack is the path of n passages from y0 to y1, the first centered on x0. */
const pack = (x0: number, count: number, y0: number, y1: number): string =>
  Array.from(
    { length: count },
    (_, i) => `M${n(x0 + i * PITCH)} ${n(y0)}V${n(y1)}`,
  ).join("");

/**
 * plates draws a gasketed plate and frame exchanger: a pack of plates hung from a
 * carrying bar, pressed between the fixed frame plate and a pressure plate. The two
 * media take turns between the plates. All four ports leave the frame plate, flanged:
 * the hot inlet, the cold outlet, the cold inlet, and the hot outlet, from the top.
 */
const plates = (sizing: Sizing): Exchanger => {
  const count = 9;
  const span = count * PITCH - PLATE.gap;
  const [p0, p1] = [-span / 2, span / 2];
  const radii = sizing.widths.map((width) => width / (2 * sizing.px));
  // Leave room for both flange rings and a gap between neighboring pipes.
  const gap = (i: number) => radii[i] + radii[i + 1] + 2 * Part.OUT + 2;
  const middle = Math.max(24, gap(1) / 2);
  const ys = [
    -middle - Math.max(18, gap(0)),
    -middle,
    middle,
    middle + Math.max(18, gap(2)),
  ];
  const extra = Math.max(
    0,
    -ys[0] + radii[0] + Part.OUT - 66,
    ys[3] + radii[3] + Part.OUT - 73,
  );
  const [top, floor] = [-66 - extra, 76 + extra];
  const fx = p0 - 13;
  const col = p1 + 46;
  const port = fx - 3;
  return {
    shapes:
      F(
        Sketch.plate(fx, top, 11, floor - 3 - top),
        Sketch.plate(fx + 11, top + 2, col - fx - 11, 5),
        Sketch.plate(fx + 11, 56 + extra, col - fx - 11, 4),
        Sketch.plate(p1 + 2, top + 8, 8, 114 + 2 * extra),
        Sketch.plate(col, top, 8, floor - 3 - top),
        Sketch.plate(fx - 4, floor - 3, 19, 3),
        Sketch.plate(col - 5.5, floor - 3, 19, 3),
      ) +
      passage(
        pack(p0 + PLATE.w / 2, count, -48 - extra, 48 + extra),
        PLATE.w,
        BORE,
        "round",
      ) +
      flanged(ys.map((y, i) => flanges(port, radii[i], y))),
    x0: port - HALF,
    x1: col - 5.5 + 19 + 0.5,
    y0: top - 0.5,
    y1: floor + 0.5,
    handles: ys.map((y, i): Sketch.Handle => [String(i + 1), "left", [port, y]]),
  };
};

/** HEADER is the radius of a plate fin exchanger's header. */
const HEADER = 14;

/**
 * plateFin draws a brazed plate fin exchanger: an aluminum core of thin passages, with
 * a half round header for each of three streams on its top and its bottom faces. Each
 * stream takes every third passage.
 */
const plateFin = (sizing: Sizing): Exchanger => {
  const count = 12;
  const span = count * PITCH - PLATE.gap;
  const [x0, x1] = [-span / 2 - 3, span / 2 + 3];
  const [y0, y1] = [-70, 70];
  const core = Sketch.rounded(0, 0, x1 - x0, y1 - y0, 2);
  const headers = [-34, 0, 34].flatMap((x, i) => [
    shellOf(
      Sketch.arcPoints([x, y0], HEADER, HEADER, 2 * Q, 4 * Q, 49),
      [{ side: "top", at: x }],
      portsOf(sizing, i + 1),
    ),
    shellOf(
      Sketch.arcPoints([x, y1], HEADER, HEADER, 0, 2 * Q, 49),
      [{ side: "bottom", at: x }],
      portsOf(sizing, i + 4),
    ),
  ]);
  const outlines = headers.map((v) => v.outline).join("");
  return {
    shapes:
      ground(core + outlines) +
      passage(
        pack(x0 + 3 + PLATE.w / 2, count, y0 + 4, y1 - 4),
        PLATE.w,
        BORE,
        "round",
      ) +
      Sketch.stroke(core, LINE, WALL) +
      tint(outlines, LIQUID) +
      walls(headers.map((v) => v.walls).join("")),
    x0: x0 - WALL / 2,
    x1: x1 + WALL / 2,
    y0: headers[0].ports[0][1],
    y1: headers[1].ports[0][1],
    handles: [
      ...[0, 2, 4].map((k, i): Sketch.Handle => [
        String(i + 1),
        "top",
        headers[k].ports[0],
      ]),
      ...[1, 3, 5].map((k, i): Sketch.Handle => [
        String(i + 4),
        "bottom",
        headers[k].ports[0],
      ]),
    ],
  };
};

/** GAP is how far a line that passes under another stops short of each side of it. */
const GAP = 3;
/** TAPER is the length over which a passage widens to the width of its pipe. */
const TAPER = 6;

/** Sizing holds the widths of the pipes at a node's handles, in pixels on the canvas,
 * and how many of those pixels a unit of the drawing takes. */
interface Sizing {
  widths: number[];
  px: number;
}

// Map numbered handles to the order in which their vessel cuts the openings.
const portsOf = ({ widths, px }: Sizing, ...keys: number[]): Sizing => ({
  widths: keys.map((key) => widths[key - 1]),
  px,
});

// Leave a pixel of bore between the walls when a smaller node crowds the turns.
const windingWidth = (width: number, px: number): number =>
  Math.max(2 * WALL + 1, width * Math.min(1, px));

// A filled taper scales with the node. The strokes at either end keep their widths.
const tapers = (
  ports: Point[],
  w: number,
  axis: "x" | "y",
  { widths, px }: Sizing,
  opacity = BORE,
): string => {
  const paths = ports.map((at, i) => {
    const side =
      axis === "x" ? (at[0] < 0 ? "left" : "right") : at[1] < 0 ? "top" : "bottom";
    return Sketch.taper(at, side, TAPER, w, widths[i], px);
  });
  const inner = paths.map((path) => path.inner).join("");
  return (
    Sketch.fill(paths.map((path) => path.outer).join(""), Sketch.COLOR, Custom.SOLID) +
    ground(inner) +
    tint(inner, opacity)
  );
};

/**
 * spiral draws a spiral exchanger seen from its end: two passages wound around each
 * other. The first medium enters the center through a pipe on the cover and winds out.
 * The second winds in from the rim and leaves the center the same way. The pipes to the
 * center pass over the windings, which break around them.
 */
const spiral = (sizing: Sizing): Exchanger => {
  const [r0, R] = [9, 64];
  const size = windingWidth(8, sizing.px);
  // Drop a whole turn at a time so the two passages still leave on opposite sides.
  const fit = ((R - r0) * sizing.px) / (2 * (size + 0.5));
  const turns = Math.min(2.5, Math.max(0.5, Math.floor(fit - 0.5) + 0.5));
  const pitch = (R - r0) / turns;
  const end = 2 * Math.PI * turns;
  const count = Math.ceil(turns * 72);
  const reach = R + 14;
  const rim = R + 7;
  const legs = reach - TAPER;
  // Ease the radius into both straight legs so the winding meets each one tangent.
  const winding = Array.from({ length: count + 1 }, (_, i): Point => {
    const th = (end * i) / count;
    const r = r0 + (pitch * (th - Math.sin(2 * th) / 2)) / (2 * Math.PI);
    return [r * Math.cos(th), r * Math.sin(th)];
  });
  const path: Point[] = [[r0, -legs], ...winding, [-R, -legs]];
  const windings = polyline(path) + polyline(path.map(([x, y]) => [-x, -y]));
  const center = `M${r0} ${-legs}V0M${-r0} 0V${legs}`;
  const ports: Point[] = [
    [r0, -reach],
    [-R, -reach],
    [R, reach],
    [-r0, reach],
  ];
  // The gaps under the center pipes reach past the outermost winding they cross.
  const under = R + 2;
  // At small scales a wide pipe can reach beyond the rim on either side.
  const edge = rim + WALL / 2;
  const overhang = (width: number): number =>
    Math.min(0, edge - R - width / (2 * sizing.px));
  const disc = Sketch.rounded(0, 0, 2 * rim, 2 * rim, rim);
  const paint = `fill="${Sketch.GROUND}" stroke="${LINE}" stroke-width="${WALL}"`;
  const rimmed = `<path d="${disc}" ${paint} />`;
  return {
    shapes:
      rimmed +
      passage(windings, size) +
      Sketch.stroke(
        `M${r0} 0V${-under}M${-r0} 0V${under}`,
        Sketch.GROUND,
        size + 2 * GAP * sizing.px,
        {
          cap: "butt",
        },
      ) +
      passage(center, size) +
      tapers(ports, size, "y", sizing),
    x0: -edge,
    x1: edge,
    padding: {
      left: overhang(sizing.widths[1]),
      right: overhang(sizing.widths[2]),
      top: 0,
      bottom: 0,
    },
    y0: -reach - LAP,
    y1: reach + LAP,
    handles: [
      ["1", "top", ports[0]],
      ["2", "top", ports[1]],
      ["3", "bottom", ports[2]],
      ["4", "bottom", ports[3]],
    ],
  };
};

/** COIL is the width of a coil's tube. */
const COIL = Tube.SMALL;

// Keep each nozzle at its handle as the pipe widens on the curve of the vessel.
const shellOf = (
  pts: Point[],
  nozzles: Nozzle[],
  { widths, px }: Sizing,
  span = 18,
): Sketch.Opened => {
  const base = vessel(pts, nozzles);
  if (px === 1 && widths.every((width) => width === Tube.DEFAULT_WIDTH)) return base;
  return Sketch.open(
    pts,
    nozzles.map((nozzle, i) => {
      const horizontal = nozzle.side === "left" || nozzle.side === "right";
      const at = base.ports[i][horizontal ? 0 : 1];
      // Taper beyond the fillets when a wide pipe exceeds the space on a header.
      const portSize = (widths[i] - WALL) / px + WALL;
      const size = Math.min(span + WALL, portSize);
      const opening = { ...nozzle, size };
      const reach = Sketch.reachTo(pts, opening, at);
      if (portSize > size) return { ...opening, portSize, reach, fillet: reach / 2 };
      return { ...opening, reach, fillet: Math.min(reach, Sketch.VESSEL_FILLET) };
    }),
  );
};

// Two tangent arcs join the winding to a fixed port. A deep offset adds a vertical
// stretch between quarter turns. For a shallow one each arc covers half the rise.
const offset = ([x, y]: Point, [endX, endY]: Point): string => {
  const dx = (endX - x) / 2;
  const dy = Math.min(dx, (endY - y) / 2);
  const r = n((dx * dx + dy * dy) / (2 * dy));
  return (
    `A${r} ${r} 0 0 1 ${xy([x + dx, y + dy])}` +
    `V${n(endY - dy)}A${r} ${r} 0 0 0 ${xy([endX, endY])}`
  );
};

const winding = (
  ports: Point[],
  halfSpan: number,
  size: number,
  turns: number,
  sizing: Sizing,
  radius = Math.max(COIL, size / sizing.px) / 2 + 0.75,
  inset = 0,
): string => {
  const [[left, inlet], [right, outlet]] = ports;
  const top = inlet + inset;
  const bottom = outlet - inset;
  const bend = Math.min((bottom - top) / (4 * turns), radius);
  const span = halfSpan - bend;
  const drop = (bottom - top - 4 * turns * bend) / (2 * turns - 1);
  let path = `M${n(left + TAPER)} ${inlet}`;
  if (n(inset) > 0) path += offset([left + TAPER, inlet], [-span, top]);
  let behind = "";
  for (let i = 0; i < 2 * turns; i++) {
    const front = i % 2 === 0;
    const y = top + i * (2 * bend + drop);
    path += `L${front ? span : -span} ${n(y)}a${bend} ${bend} 0 0 ${front ? 1 : 0} 0 ${2 * bend}`;
    if (!front) behind += `M${span} ${n(y - drop)}L${-span} ${n(y)}`;
  }
  path +=
    n(inset) > 0
      ? `H${span}${offset([span, bottom], [right - TAPER, outlet])}`
      : `H${n(right - TAPER)}`;
  return (
    passage(path, size) +
    Sketch.stroke(behind, Sketch.GROUND, size, { extra: ' stroke-opacity="0.15"' }) +
    tapers(ports, size, "x", sizing)
  );
};

/**
 * bath draws a coil in a bath: a vertical vessel of the bath medium with a coil of the
 * tube medium inside it, whose runs behind the axis are dimmer. The coil enters through
 * the wall near the top and leaves near the bottom. The bath enters below and leaves
 * high on the right.
 */
const bath = (sizing: Sizing): Exchanger => {
  const [w, h] = [100, 150];
  const v = shellOf(
    Sketch.capsulePoints(0, 0, w, h, w / 4),
    [
      { side: "left", at: -34 },
      { side: "right", at: 44 },
      { side: "bottom", at: 0 },
      { side: "right", at: -40 },
    ],
    sizing,
    40,
  );
  const surface = surfaceOf(-h / 2, h / 2, 0.84);
  const size = windingWidth(COIL, sizing.px);
  const fit = ((v.ports[1][1] - v.ports[0][1]) * sizing.px) / (2 * (size + 0.5));
  const turns = Math.min(4, Math.max(1, Math.floor(fit)));
  return {
    shapes:
      ground(v.outline) +
      tint(v.outline, GAS) +
      tint(below(v, surface), LIQUID) +
      walls(v.walls + Sketch.chord(v.points, surface)) +
      winding(v.ports.slice(0, 2), w / 2 - 18, size, turns, sizing),
    x0: v.ports[0][0],
    x1: v.ports[1][0],
    y0: -h / 2 - WALL / 2,
    y1: v.ports[2][1],
    handles: [
      ["1", "left", v.ports[0]],
      ["2", "right", v.ports[1]],
      ["3", "bottom", v.ports[2]],
      ["4", "right", v.ports[3]],
    ],
  };
};

/**
 * jacketed draws a vertical vessel with a jacket around its lower part. The jacket's
 * medium enters low on the left and leaves high on the right. The vessel's drain passes
 * through the jacket.
 */
const jacketed = (sizing: Sizing): Exchanger => {
  const [w, h, gap] = [80, 130, 8];
  const top = -h / 2 + 34;
  const knee = h / 2 - w / 4;
  const inner = Sketch.capsulePoints(0, 0, w, h, w / 4);
  const outer = Sketch.cut(
    Sketch.capsulePoints(0, 0, w + 2 * gap, h + 2 * gap, (w + 2 * gap) / 4),
    "y",
    top,
  );
  const jacket = shellOf(
    outer,
    [
      { side: "left", at: knee - 8 },
      { side: "right", at: top + 24 },
      { side: "bottom", at: 0 },
    ],
    portsOf(sizing, 3, 4, 2),
  );
  const drain: Nozzle = { side: "bottom", at: 0 };
  const v = shellOf(
    inner,
    [
      { side: "top", at: 0 },
      { ...drain, reach: Sketch.reachTo(inner, drain, jacket.ports[2][1]) },
    ],
    portsOf(sizing, 1, 2),
  );
  const surface = surfaceOf(-h / 2, h / 2, 0.62);
  return {
    shapes:
      ground(jacket.outline) +
      tint(jacket.outline, LIQUID) +
      walls(jacket.walls) +
      ground(v.outline) +
      tint(v.outline, GAS) +
      tint(below(v, surface), LIQUID) +
      walls(v.walls + Sketch.chord(v.points, surface)),
    x0: jacket.ports[0][0],
    x1: jacket.ports[1][0],
    y0: v.ports[0][1],
    y1: jacket.ports[2][1],
    handles: [
      ["1", "top", v.ports[0]],
      ["2", "bottom", jacket.ports[2]],
      ["3", "left", jacket.ports[0]],
      ["4", "right", jacket.ports[1]],
    ],
  };
};

const JACKET_DIAMETER = 34;

/**
 * pipeInPipe draws a jacket around one length of line. The line runs through the
 * jacket, and the jacket's medium enters on the bottom right and leaves on the top
 * left.
 */
const pipeInPipe = (sizing: Sizing): Exchanger => {
  const [w, h] = [220, JACKET_DIAMETER];
  const jacket = shellOf(
    Sketch.boxPoints(0, 0, w, h, 8),
    [
      { side: "bottom", at: w / 2 - 22 },
      { side: "top", at: -w / 2 + 22 },
    ],
    portsOf(sizing, 4, 3),
  );
  const size = windingWidth(Tube.DEFAULT_WIDTH, sizing.px);
  const straight =
    sizing.px === 1 && sizing.widths.slice(0, 2).every((v) => v === size);
  const end = straight ? w / 2 + LAP : w / 2 - TAPER;
  const ports: Point[] = [
    [-w / 2, 0],
    [w / 2, 0],
  ];
  return {
    shapes:
      ground(jacket.outline) +
      tint(jacket.outline, LIQUID) +
      walls(jacket.walls) +
      passage(`M${-end} 0H${end}`, size) +
      (straight ? "" : tapers(ports, size, "x", sizing)),
    x0: -w / 2 - LAP,
    x1: w / 2 + LAP,
    y0: jacket.ports[1][1],
    y1: jacket.ports[0][1],
    handles: [
      ["1", "left", ports[0]],
      ["2", "right", ports[1]],
      ["3", "top", jacket.ports[1]],
      ["4", "bottom", jacket.ports[0]],
    ],
  };
};

/**
 * airCooled draws an air cooled exchanger: finned tubes between two header boxes, with
 * a plenum and a fan seen from its side below them, which push air up through the
 * tubes. The medium enters the left header and leaves the right one. The fan's blades
 * are lit while it runs.
 */
const airCooled = (sizing: Sizing): Exchanger => {
  const w = 220;
  const xh = w / 2;
  const headers = [
    shellOf(
      Sketch.boxPoints(-xh, 0, 16, 52, 8),
      [{ side: "left", at: -12 }],
      portsOf(sizing, 1),
    ),
    shellOf(
      Sketch.boxPoints(xh, 0, 16, 52, 8),
      [{ side: "right", at: 12 }],
      portsOf(sizing, 2),
    ),
  ];
  const [xa, xb] = [-xh + 8, xh - 8];
  const rows = [-12, 0, 12];
  let fins = "";
  for (const o of rows)
    for (let x = xa + 3; x < xb - 1; x += 3) fins += `M${x} ${o - 5}V${o + 5}`;
  const fy = 50;
  const plenum = `M${xa + 6} 22H${xb - 6}L64 ${fy}H-64Z`;
  const ring = Sketch.rounded(0, fy + 4, 128, 8, 1);
  // Seen from the side, the blades of a still fan stand where their turn left them.
  const blades = [52, -26]
    .map((x) => `M${x - 6} ${n(fy + 5.6)}L${x + 6} ${n(fy + 2.4)}`)
    .join("");
  const outlines = headers.map((v) => v.outline).join("");
  return {
    shapes:
      Sketch.paint(Sketch.BACK, { d: plenum }) +
      Sketch.stroke(fins, LINE, 1, { cap: "butt", extra: ' stroke-opacity="0.7"' }) +
      walls(rows.map((o) => `M${xa} ${o}H${xb}`).join(""), TUBE, "butt") +
      F(
        Sketch.plate(xa, -23, xb - xa, 4),
        Sketch.plate(xa, 19, xb - xa, 4),
        Sketch.plate(-1.5, fy + 8, 3, 8),
        Sketch.plate(-9, fy + 16, 18, 14, 2),
      ) +
      ground(outlines + ring) +
      tint(outlines, LIQUID) +
      walls(headers.map((v) => v.walls).join("")) +
      Sketch.stroke(blades, Sketch.REST, 3, { className: ROTOR }) +
      Sketch.stroke(ring, Sketch.STEEL.edge, 1),
    x0: headers[0].ports[0][0],
    x1: headers[1].ports[0][0],
    y0: -26 - WALL / 2,
    y1: fy + 30.5,
    handles: [
      ["1", "left", headers[0].ports[0]],
      ["2", "right", headers[1].ports[0]],
    ],
  };
};

/**
 * vaporizer draws an ambient vaporizer: a cold liquid climbs and falls through finned
 * legs, warmed by the air around them, and leaves as gas. It boils at the bend between
 * the second leg and the third. Frost covers the first leg and the top of the second.
 */
const vaporizer = (sizing: Sizing): Exchanger => {
  const xs = [-54, -18, 18, 54];
  const [yt, yb, foot] = [-72, 64, 84];
  const mid = (yt + yb) / 2;
  const [slabW, slabH] = [22, yb - yt - 12];
  const slabs = xs.map((x) => Sketch.rounded(x, mid, slabW, slabH, 2)).join("");
  const fins = xs
    .flatMap((x) => [-7.8, 7.8].map((o) => `M${n(x + o)} ${yt + 7}V${yb - 7}`))
    .join("");
  // The frost on the second leg ends at the middle of its height.
  const top = Sketch.cut(Sketch.boxPoints(xs[1], mid, slabW, slabH, 2), "y", mid, -1);
  const frost = Sketch.rounded(xs[0], mid, slabW, slabH, 2) + closed(top);
  const size = windingWidth(Tube.DEFAULT_WIDTH, sizing.px);
  const straight = sizing.px === 1 && sizing.widths.every((v) => v === size);
  const end = straight ? foot + LAP : foot - TAPER;
  const ports: Point[] = [
    [xs[0], foot],
    [xs[3], foot],
  ];
  const liquid = Sketch.curve(
    [
      [xs[0], end],
      [xs[0], yt],
      [xs[1], yt],
      [xs[1], yb],
      [(xs[1] + xs[2]) / 2, yb],
    ],
    BEND,
  );
  const gas = Sketch.curve(
    [
      [(xs[1] + xs[2]) / 2, yb],
      [xs[2], yb],
      [xs[2], yt],
      [xs[3], yt],
      [xs[3], end],
    ],
    BEND,
  );
  const bore = size - 2 * WALL;
  return {
    shapes:
      ground(slabs) +
      Sketch.stroke(slabs + fins, LINE, 1, { cap: "butt" }) +
      Sketch.fill(frost, Sketch.KEY, undefined, ` fill-opacity="${FROST}"`) +
      walls(liquid + gas, size, "butt") +
      Sketch.stroke(liquid + gas, Sketch.GROUND, bore, { cap: "butt" }) +
      walls(liquid, bore, "butt", ` stroke-opacity="${BORE}"`) +
      walls(gas, bore, "butt", ` stroke-opacity="${GAS}"`) +
      (straight
        ? ""
        : tapers([ports[0]], size, "y", sizing) +
          tapers([ports[1]], size, "y", portsOf(sizing, 2), GAS)),
    x0: xs[0] - slabW / 2 - 0.5,
    x1: xs[3] + slabW / 2 + 0.5,
    y0: yt - Tube.DEFAULT_WIDTH / 2,
    y1: foot + LAP,
    handles: [
      ["1", "bottom", ports[0]],
      ["2", "bottom", ports[1]],
    ],
  };
};

/**
 * general draws the general exchanger, ISO's circle with the tube side as a zigzag: a
 * round shell full of the shell medium, with the tube medium passing through it. The
 * tube side enters on the left and leaves on the right, and the shell side enters on
 * top and leaves below.
 */
const general = (sizing: Sizing): Exchanger => {
  const size = windingWidth(COIL, sizing.px);
  const r = 40;
  const s = r / 30;
  const shell = shellOf(
    Sketch.arcPoints([0, 0], r, r, -Math.PI, Math.PI, 97).slice(0, -1),
    [
      { side: "left", at: 0 },
      { side: "right", at: 0 },
      { side: "top", at: 0 },
      { side: "bottom", at: 0 },
    ],
    sizing,
    40,
  );
  const zig = Sketch.curve(
    [
      [shell.ports[0][0] + TAPER, 0],
      [-14.6 * s, 0],
      [0, -14.8 * s],
      [0, 14.8 * s],
      [15.2 * s, 0],
      [shell.ports[1][0] - TAPER, 0],
    ],
    4,
  );
  return {
    shapes:
      ground(shell.outline) +
      tint(shell.outline, LIQUID) +
      walls(shell.walls) +
      passage(zig, size) +
      tapers(shell.ports.slice(0, 2), size, "x", sizing),
    x0: shell.ports[0][0],
    x1: shell.ports[1][0],
    y0: shell.ports[2][1],
    y1: shell.ports[3][1],
    handles: [
      ["1", "left", shell.ports[0]],
      ["2", "right", shell.ports[1]],
      ["3", "top", shell.ports[2]],
      ["4", "bottom", shell.ports[3]],
    ],
  };
};

const KINDS = {
  uTube,
  fixedTubeSheet,
  floatingHead,
  kettle,
  plates,
  plateFin,
  jacketed,
  pipeInPipe,
  airCooled,
  vaporizer,
  general,
  spiral,
  bath,
} as const satisfies Record<string, (sizing: Sizing) => Exchanger>;

/** KindName names a kind of heat exchanger. */
type KindName = keyof typeof KINDS;

/** Behavior names what an exchanger shows: a fan that runs, or nothing. */
type Behavior = "machine" | "still";

const ACTIVE = "active";

const part = (key: string, name: string, className: string): schematic.symbol.Part => ({
  key,
  name,
  selectors: [`.${className}`],
});

/**
 * looksOf returns the parts and looks of an exchanger whose drawing is shapes. Its
 * media and the walls that hold them take the node's color, and a fan's blades are lit
 * while it runs.
 */
const looksOf = (shapes: string): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const parts: schematic.symbol.Part[] = [];
  const looks: schematic.symbol.Look[] = [];
  if (shapes.includes(Custom.SOLID)) {
    parts.push(part("solid", "Medium", Custom.SOLID));
    looks.push({ key: "solid", part: "solid", fill: Custom.NODE });
  }
  parts.push(part("wall", "Walls", WALL_CLASS));
  looks.push({ key: "wall", part: "wall", stroke: Custom.NODE });
  if (shapes.includes(ROTOR)) {
    parts.push(part("rotor", "Rotor", ROTOR));
    looks.push({
      key: "rotor",
      part: "rotor",
      when: { type: "equals", state: ACTIVE, values: [1] },
      stroke: Custom.LIT,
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
  still: {},
};

const specOf = (
  e: Exchanger,
  behavior: Behavior,
  centered: boolean,
): schematic.symbol.Spec => {
  const [X, Y] = [n(Math.max(-e.x0, e.x1)), n(Math.max(-e.y0, e.y1))];
  // The box and the handles round alike, so a handle on the edge stays on it.
  const handles = e.handles.map(([key, side, p]): Sketch.Handle => [
    key,
    side,
    [n(p[0]), n(p[1])],
  ]);
  const box = centered
    ? { x0: -X, x1: X, y0: -Y, y1: Y }
    : { x0: n(e.x0), x1: n(e.x1), y0: n(e.y0), y1: n(e.y1) };
  const laid = Sketch.layout({ shapes: e.shapes, handles, padding: e.padding, ...box });
  return Sketch.createBuiltin(laid, { ...BEHAVIORS[behavior], ...looksOf(e.shapes) });
};

type CoilConfig = Partial<
  Pick<
    schematic.SymbolNodeConfig,
    "turns" | "tubeSize" | "scale" | "coilDepth" | "coilSpan"
  >
>;

// The bath sets the frame. Reserve room for the largest pipe on both ends before
// fitting the tube size and turns. Editing depth leaves the fitted winding intact.
const fitWinding = (config: CoilConfig, scale = config.scale) => {
  const { turns = 4, tubeSize = 1, coilDepth, coilSpan } = config;
  const px = Primitive.resolveScale(scale);
  const factor = Math.max(1, COIL_MIN_SCALE / px);
  const span = (COIL_WIDTH * factor) / 2;
  const height = (COIL_HEIGHT * factor) / 2;
  const room = COIL_HEIGHT * Math.max(COIL_MIN_SCALE, px) - Math.max(...Tube.WIDTHS);
  const sizes = (count: number, depth: number) =>
    Tube.WIDTHS.findLastIndex((width) => 2 * count * (width + WALL) <= depth) + 1;
  const fittedSize = Math.min(tubeSize, sizes(1, room));
  const size = Tube.WIDTHS[fittedSize - 1];
  const pitch = 2 * (size + WALL);
  const fittedTurns = Math.min(turns, Math.floor(room / pitch));
  const minimum = fittedTurns * pitch;
  const depth =
    coilDepth == null ? room : Math.max(minimum, Math.min(room, coilDepth * px));
  const radius = (size + WALL) / (2 * px);
  const maxSpan = 2 * (span - TAPER - radius);
  // Leave space for both bends and at least half a turn's rise so a narrow
  // winding still reads as a coil at full depth.
  const minSpan = Math.min(
    maxSpan,
    Math.max(4 * radius, room / (2 * fittedTurns * px)),
  );
  const width = Math.max(minSpan, Math.min(maxSpan, coilSpan ?? 92 * factor));
  return {
    px,
    span,
    height,
    radius,
    size,
    width,
    minSpan,
    maxSpan,
    depth: depth / px,
    minDepth: minimum / px,
    maxDepth: room / px,
    limits: {
      turns: fittedTurns,
      tubeSize: fittedSize,
      maxTurns: Math.min(12, Math.floor(depth / pitch)),
      maxTubeSize: sizes(fittedTurns, depth),
    },
  };
};

/** The turns and tubing that fit the winding at the current scale. */
export const coilLimits = (config: CoilConfig) => fitWinding(config).limits;

/** The winding expands about the center of its frame without moving the ports. */
export const coilDimensions = (config: CoilConfig): Custom.Dimension[] => {
  const { width, minSpan, maxSpan, depth, minDepth, maxDepth, radius, limits } =
    fitWinding(config);
  const x = COIL_WIDTH / 2;
  const y = COIL_HEIGHT / 2;
  // Use the right bend nearest the center, away from the corner controls.
  const step = (depth - 2 * radius) / (2 * limits.turns - 1);
  const gripY = y + (limits.turns % 2 === 0 ? step : -step) / 2;
  return [
    {
      key: "coilSpan",
      label: "Coil span",
      value: width,
      min: minSpan,
      max: maxSpan,
      axis: "x",
      multiplier: 2,
      at: { x: x + width / 2, y: gripY },
    },
    {
      key: "coilDepth",
      label: "Coil depth",
      value: depth,
      min: minDepth,
      max: maxDepth,
      axis: "y",
      multiplier: 2,
      at: { x, y: y + depth / 2 },
    },
  ];
};

/** Draws the coil independently of the bath. Each end takes the width of the
 * attached pipe. The gap between neighboring passes is at least one wall. */
export const coil = (
  config: CoilConfig = {},
  tubes?: Custom.Tubes,
  scale = config.scale,
): schematic.symbol.Spec => {
  const { px, size, span, height, width, depth, maxDepth, radius, limits } = fitWinding(
    config,
    scale,
  );
  const widths = ["1", "2"].map((key) => tubes?.get(key) ?? size);
  const y = maxDepth / 2;
  const ports: Point[] = [
    [-span, -y],
    [span, y],
  ];
  const inset = (width: number) => height - y - Math.max(width, size) / (2 * px);
  return specOf(
    {
      shapes: winding(
        ports,
        width / 2,
        size,
        limits.turns,
        { widths, px },
        radius,
        (maxDepth - depth) / 2,
      ),
      x0: -span,
      x1: span,
      y0: -height,
      y1: height,
      padding: { top: inset(widths[0]), bottom: inset(widths[1]), left: 0, right: 0 },
      handles: [
        ["1", "left", ports[0]],
        ["2", "right", ports[1]],
      ],
    },
    "still",
    false,
  );
};

// Keep one wall of clearance between adjacent ports. The plate frame already
// spaces its flanges individually.
const fit = (kind: KindName, initial: Exchanger, sizing: Sizing): Exchanger => {
  const build = KINDS[kind];
  if (kind === "plates") return build(sizing);
  const { widths, px } = sizing;
  let scale = px;
  if (kind === "pipeInPipe")
    scale = Math.max(px, (Math.max(widths[0], widths[1]) + 2 * WALL) / JACKET_DIAMETER);
  scale = Sketch.clearance(initial.handles, widths, scale);
  const e = build({ widths, px: scale });
  return scale === px ? e : Sketch.expand(e, scale / px);
};

const KEPT = 32;

/** sized draws the passages of an exchanger to meet the pipes on its handles. */
export const sized = (
  kind: KindName,
  dimensions?: dimensions.Dimensions,
): Custom.Sized => {
  const build = KINDS[kind];
  const behavior = kind === "airCooled" ? "machine" : "still";
  const initial = build({
    px: 1,
    widths: Array.from({ length: 6 }, () => Tube.DEFAULT_WIDTH),
  });
  const base = specOf(initial, behavior, dimensions != null);
  const drawn = new Map<string, schematic.symbol.Spec>();
  return {
    frame: {
      dimensions: dimensions ?? {
        width: n(n(initial.x1) - n(initial.x0)),
        height: n(n(initial.y1) - n(initial.y0)),
      },
    },
    draw: (tubes, scale) => {
      if (!tubes?.size && kind !== "general" && kind !== "spiral" && kind !== "bath")
        return base;
      const px = Primitive.resolveScale(scale);
      const widths = initial.handles.map(
        ([key]) => tubes?.get(key) ?? Tube.DEFAULT_WIDTH,
      );
      if (px === 1 && widths.every((width) => width === Tube.DEFAULT_WIDTH))
        return base;
      const key = `${px} ${widths.join(" ")}`;
      let spec = drawn.get(key);
      if (spec == null) {
        spec = specOf(fit(kind, initial, { widths, px }), behavior, dimensions != null);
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
