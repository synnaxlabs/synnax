// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { joints } from "@/schematic/edge/common/lines/joints";
import { Labels } from "@/schematic/edge/common/lines/labels";
import { type Line, widthOf } from "@/schematic/edge/common/lines/layout";
import { Strokes } from "@/schematic/edge/common/lines/strokes";
import { Route } from "@/schematic/edge/common/route";
import { type Draw, type Glyph, type Stroke, tubular } from "@/schematic/edge/spec";
import { GroupBox } from "@/schematic/node/groupBox";

/** BASE is the stroke width the sizes below are given at. */
const BASE = 2;

/**
 * @returns the color of a line that has no color of its own. A tube draws in the
 * default color of a symbol, and a signal line one step lighter.
 */
export const inkOf = (draw: Draw): string =>
  tubular(draw) ? "var(--pluto-gray-l10)" : "var(--pluto-gray-l9)";

/** TEXT is the color of the label of a line that has no color of its own. */
export const TEXT = "var(--pluto-gray-l10)";

/** PEN is the width of a signal line at the base stroke width: a tube's wall. */
const PEN = 1.5;

/** STEP is the spacing that glyphs aim for. */
const STEP = 40;

/** DASH and GAP are the lengths of ink and space in a dashed line. */
const DASH = 10;
const GAP = 5;

/** Fluid power marks reach beyond each wall. */
const REACH = 3;
const FOOT = 5;
const SPACING = 5;

/** CIRCLE is the diameter of a data circle, which keeps CIRCLE_CLEAR from the line. */
const CIRCLE = 6;
const CIRCLE_CLEAR = 2;

/** CROSS is the size of a capillary cross. */
const CROSS = 8;

/** END is the length at each end of a line, under and beside its symbol, that holds no
 * glyph. */
const END = Route.TUCK + 6;

/** Ribs and signal marks stop short of bends, tapers and the bore they join. */
export const clearOf = (end?: joints.End): number =>
  Math.max(END, end?.bend?.radius ?? 0, end?.stop ?? 0, end?.reach ?? 0);

/** CLEAR is the space a glyph keeps from corners, crossings, and labels. */
const CLEAR = 4;

/** UNDERTONE is the strength of the line that shows through the gaps of a dash. */
const UNDERTONE = 0.3;

const parallel = (a: number, b: number): boolean => {
  const d = Math.abs(a - b) % 180;
  return d < 1 || d > 179;
};

/** restsOf returns the spans of a part where no glyph may sit. */
const restsOf = (line: Line, part: Strokes.Part): Strokes.Span[] => {
  const rests: Strokes.Span[] = [
    [-Infinity, part.first ? clearOf(line.joint?.ends[0]) : CLEAR],
    [part.length - (part.last ? clearOf(line.joint?.ends[1]) : CLEAR), Infinity],
  ];
  const near = (p: xy.XY, reach: number, half: number): void => {
    const d = xy.sub(p, part.from);
    const t = d.x * part.u.x + d.y * part.u.y;
    const off = Math.abs(-d.x * part.u.y + d.y * part.u.x);
    if (off < reach) rests.push([t - half, t + half]);
  };
  // A line that crosses at a slant covers more of the part.
  const sin = (d: xy.XY): number => Math.abs(part.u.x * d.y - part.u.y * d.x);
  for (const g of line.gaps)
    near(g.at, 1, (g.over / 2 + joints.GAP) / sin(g.direction) + CLEAR);
  for (const b of line.bridges) near(b.at, 1, b.under / 2 / sin(b.direction) + CLEAR);
  // A wall's mark covers the line from its inside end to its outside end.
  for (const { at, out, mark, depth } of line.wallCrossings ?? []) {
    const d = xy.sub(at, part.from);
    if (Math.abs(-d.x * part.u.y + d.y * part.u.x) >= 1) continue;
    const t = d.x * part.u.x + d.y * part.u.y;
    const [lo, hi] = GroupBox.reachOf(mark, depth);
    rests.push(
      xy.dot(out, part.u) >= 0
        ? [t + lo - CLEAR, t + hi + CLEAR]
        : [t - hi - CLEAR, t - lo + CLEAR],
    );
  }
  // A label's baseline sits at most its size past the gap beside the line.
  for (const label of line.labels)
    if (parallel(label.angle, part.angle))
      near(
        label.at,
        line.width / 2 + Labels.GAP + label.look.size + 1,
        Labels.spanOf(label) / 2 + CLEAR,
      );
  return rests;
};

interface Shape {
  /** extent is the length the glyph takes along the line. */
  extent: number;
  /** body draws the glyph centered on the origin, along the x axis. */
  body: ReactElement;
}

const shapeOf = (glyph: Glyph, scale: number, pen: number): Shape => {
  switch (glyph) {
    case "cross": {
      const z = (CROSS * scale) / 2;
      return {
        extent: 2 * z + pen,
        body: <path d={`M${-z},${-z}L${z},${z}M${-z},${z}L${z},${-z}`} />,
      };
    }
    case "circle": {
      const r = (CIRCLE * scale) / 2;
      const c = CIRCLE_CLEAR * scale;
      const ground = CSS.BE("lines", "ground");
      return {
        extent: 2 * (r + c) + pen,
        body: (
          <>
            <circle r={r + c} className={ground} stroke="none" />
            <circle r={r} className={ground} />
          </>
        ),
      };
    }
  }
};

const marks = (
  line: Line,
  ps: Strokes.Part[],
  shape: Shape,
  step: number,
): ReactElement[] => {
  const glyphs: ReactElement[] = [];

  const at = (p: Strokes.Part, t: number): void => {
    const c = xy.translate(p.from, xy.scale(p.u, t));
    glyphs.push(
      <g key={glyphs.length} transform={`translate(${c.x},${c.y}) rotate(${p.angle})`}>
        {shape.body}
      </g>,
    );
  };
  const room = ([a, b]: Strokes.Span): number => b - a;
  let best: { part: Strokes.Part; span: Strokes.Span } | null = null;
  for (const p of ps)
    for (const span of Strokes.free(p.length, restsOf(line, p))) {
      for (const t of Strokes.spread(span, shape.extent, step)) at(p, t);
      if (best == null || room(span) > room(best.span)) best = { part: p, span };
    }
  // A line too short for even spacing still shows what it is, if one glyph fits.
  if (glyphs.length === 0 && best != null && room(best.span) >= shape.extent)
    at(best.part, (best.span[0] + best.span[1]) / 2);
  return glyphs;
};

interface TubeMarksProps {
  line: Line;
  radius: number;
  kind: "hydraulic" | "pneumatic";
  ink: string;
}

export const TubeMarks = ({
  line,
  radius,
  kind,
  ink,
}: TubeMarksProps): ReactElement => {
  const h = line.width / 2 + REACH;
  const shape: Shape =
    kind === "hydraulic"
      ? {
          extent: FOOT + PEN,
          body: <path d={`M${-FOOT / 2},${-h}V${h}h${FOOT}`} />,
        }
      : {
          extent: SPACING + 2 * h + PEN,
          body: (
            <>
              {[-SPACING / 2, SPACING / 2].map((x) => (
                <line key={x} x1={x - h} y1={h} x2={x + h} y2={-h} />
              ))}
            </>
          ),
        };
  return (
    <g
      stroke={ink}
      strokeWidth={PEN}
      fill="none"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {marks(line, Strokes.parts(line.drawn ?? line.points, radius), shape, STEP)}
    </g>
  );
};

/** penWidth returns the width of the pen that draws a signal line. */
export const penWidth = (stroke: Stroke, strokeWidth: number): number =>
  stroke.heavy === true ? widthOf(stroke, strokeWidth) : (PEN * strokeWidth) / BASE;

export interface SignalProps {
  line: Line;
  stroke: Stroke;
  /** d is the line's rounded path. */
  d: string;
  radius: number;
  ink: string;
}

/**
 * Signal draws a thin signal line. Dashes fit each straight part, with ink around every
 * corner, over a faint line that shows through their gaps. Glyphs spread evenly through
 * the clear spans of each part, away from its ends, corners, crossings, and labels.
 */
export const Signal = ({ line, stroke, d, radius, ink }: SignalProps): ReactElement => {
  const scale = Math.sqrt(line.strokeWidth / BASE);
  const pen = penWidth(stroke, line.strokeWidth);
  const ps = Strokes.parts(line.drawn ?? line.points, radius);
  let base: ReactElement;
  if (stroke.dashed !== true) base = <path d={d} />;
  else {
    const dash = DASH * scale;
    const gap = GAP * scale;
    const arcs = Strokes.corners(line.drawn ?? line.points, radius);
    base = (
      <>
        <path d={d} opacity={UNDERTONE} />
        {arcs !== "" && <path d={arcs} />}
        {ps.map((p, i) => {
          const run = `M${p.from.x},${p.from.y}L${p.to.x},${p.to.y}`;
          const f = Strokes.fit(p.length, dash, gap);
          // A round cap reaches half the pen past each end of a dash.
          return f == null ? (
            <path key={i} d={run} />
          ) : (
            <path
              key={i}
              d={run}
              strokeDasharray={`${Math.max(0.01, f.dash - pen)} ${f.gap + pen}`}
              strokeDashoffset={f.offset - pen / 2}
            />
          );
        })}
      </>
    );
  }
  return (
    <g
      stroke={ink}
      strokeWidth={pen}
      fill="none"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {base}
      {stroke.glyph != null &&
        marks(line, ps, shapeOf(stroke.glyph, scale, pen), STEP * scale)}
    </g>
  );
};
