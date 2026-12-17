// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/lines/Lines.css";

import { useMemoEach } from "@synnaxlabs/lyra/memo";
import { color } from "@synnaxlabs/x";
import { EdgeLabelRenderer, type EdgesStore, useEdgesStore } from "@xyflow/react";
import { type ReactElement, useId, useSyncExternalStore } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { useStore } from "@/schematic/edge/common/lines/context";
import { fittings } from "@/schematic/edge/common/lines/fittings";
import { joints } from "@/schematic/edge/common/lines/joints";
import {
  cornerRadius,
  type Line,
  tubeWidth,
} from "@/schematic/edge/common/lines/layout";
import { END, INK, Signal, TEXT } from "@/schematic/edge/common/lines/signal";
import { DRAFT } from "@/schematic/edge/common/lines/store";
import { Strokes } from "@/schematic/edge/common/lines/strokes";
import type { walls } from "@/schematic/edge/common/lines/walls";
import type { Pen } from "@/schematic/edge/common/pen";
import { type Draw, tubular } from "@/schematic/edge/spec";
import { Part } from "@/schematic/node/common/part";
import { GroupBox } from "@/schematic/node/groupBox";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;

/** TINT is the opacity of the medium's color inside a tube. */
const TINT = 0.28;

/** HALO is how far a selected line's halo reaches past each side of the line. */
const HALO = 3;

/** RIB is the spacing of the ribs across a hose. */
const RIB = 4;

/** RIB_STRENGTH is the opacity of a hose's ribs. */
const RIB_STRENGTH = 0.6;

/** clearOf returns how far from an end a hose's ribs start, clear of the part of a
 * bend that the end draws or leaves to another line, the bore of a main, and the end's
 * own taper. */
const clearOf = (end?: joints.End): number =>
  Math.max(END, end?.bend?.radius ?? 0, end?.stop ?? 0, end?.reach ?? 0);

const selectSelected = (s: EdgesStore): string =>
  s.edges
    .filter((e) => e.selected === true)
    .map((e) => e.id)
    .join(",");

interface Look {
  /** fill is the medium's color, if the line has one. */
  fill: color.Color | undefined;
  stroke: string;
  /** label is the color of the line's label. */
  label: string;
}

interface Passes {
  jackets: ReactElement[];
  linings: ReactElement[];
  walls: ReactElement[];
  cores: ReactElement[];
  tints: ReactElement[];
  ribs: ReactElement[];
  paths: ReactElement[];
  /** over holds what draws over every line, such as the fittings at their ends. */
  over: ReactElement[];
}

const newPasses = (): Passes => ({
  jackets: [],
  linings: [],
  walls: [],
  cores: [],
  tints: [],
  ribs: [],
  paths: [],
  over: [],
});

export interface LayerProps {
  /** drawOf returns how to draw a line of each edge variant. */
  drawOf: (variant: string) => Draw;
}

/** Layer draws the lines of the schematic's store under its symbols. */
export const Layer = ({ drawOf }: LayerProps): ReactElement => {
  const store = useStore("Lines.Layer");
  const lines = useSyncExternalStore(store.subscribe, store.drawn);
  const draft = useSyncExternalStore(store.subscribeInput, store.draft);
  const guides = useSyncExternalStore(store.subscribeGuides, store.guides);
  const selected = useEdgesStore(selectSelected);
  return (
    <EdgeLabelRenderer>
      <svg className={CSS.B("lines")}>
        <Drawing
          lines={lines}
          drawOf={drawOf}
          selected={new Set(selected.split(","))}
          draftInvalid={draft?.invalid === true}
        />
        <Guides guides={guides} />
      </svg>
    </EdgeLabelRenderer>
  );
};

/** DOT is the radius of the dot at each end of a guide. */
const DOT = 2;

interface GuidesProps {
  guides: Pen.Guide[];
}

/** Guides draws what the cursor snapped to: a dashed line from the point it lines up
 * with, or a solid span across the gap it keeps from a neighbor. */
const Guides = ({ guides }: GuidesProps): ReactElement => (
  <g className={CSS.BE("lines", "guides")}>
    {guides.map(({ from, to, gap }, i) => (
      <g
        key={i}
        className={CSS.cls(
          CSS.BE("lines", "guide"),
          CSS.BEM("lines", "guide", gap ? "gap" : "align"),
        )}
      >
        <line x1={from.x} y1={from.y} x2={to.x} y2={to.y} />
        <circle cx={from.x} cy={from.y} r={DOT} />
        <circle cx={to.x} cy={to.y} r={DOT} />
      </g>
    ))}
  </g>
);

export interface DrawingProps extends LayerProps {
  lines: Line[];
  /** selected holds the keys of the lines that get a halo. */
  selected?: Set<string>;
  /** draftInvalid draws the draft line in the error color. */
  draftInvalid?: boolean;
}

const NONE = new Set<string>();

interface WallMarkProps {
  crossing: walls.Crossing;
  /** half is half the width of the line. */
  half: number;
  pins: number[];
}

/** WallMark draws the mark of a wall where a line passes through it, in a frame along
 * the line out of the container. */
const WallMark = ({
  crossing: { mark, at, out, depth },
  half,
  pins,
}: WallMarkProps): ReactElement => (
  <g
    className={CSS.BE("lines", "mark")}
    data-mark={mark}
    transform={`matrix(${out.x} ${out.y} ${-out.y} ${out.x} ${at.x} ${at.y})`}
  >
    {GroupBox.drawMark(mark, { half, depth, pins }).map((shape, i) => (
      <path
        key={i}
        d={shape.d}
        fill={shape.fill ?? "none"}
        stroke={shape.stroke}
        strokeWidth={shape.width}
        strokeLinecap={shape.cap}
        strokeLinejoin="round"
      />
    ))}
  </g>
);

/** Shaped is a fillet or taper of a line, as a piece that joins with others. */
type Shaped = Part.Piece<"shape">;

const shaped = (d: string): Shaped => ({ paint: "shape", d, box: Part.bounds(d) });

/** Input is what a line draws from. */
interface Input {
  line: Line;
  draw: Draw;
  look: Look;
  selected: boolean;
}

/** Drawn is what one line adds to a drawing. */
interface Drawn extends Input {
  /** passes holds the line's part of each tube pass. */
  passes: Passes;
  highlight: ReactElement | null;
  labels: ReactElement[];
  /** cuts are the gaps the line's bridges cut in the lines below. */
  cuts: string[];
  clip: ReactElement | null;
  bridge: ReactElement | null;
}

const keyOf = ({ line }: Input): string => line.key;

/** sameInput is true when a line draws the same as before. The store keeps a line's
 * identity while it stays the same. */
const sameInput = (a: Input, b: Input): boolean =>
  a.line === b.line &&
  a.draw === b.draw &&
  a.selected === b.selected &&
  a.look.stroke === b.look.stroke &&
  a.look.label === b.look.label &&
  (a.look.fill == null) === (b.look.fill == null);

/**
 * Drawing draws lines into an SVG. It draws tubes in passes, so walls and tints never
 * double where tubes meet, and draws every other variant with its own path. Where lines
 * cross, the line on top bridges a gap in the line below.
 */
export const Drawing = (props: DrawingProps): ReactElement => (
  <Paths {...props} resolve={Color.useResolve()} />
);

interface PathsProps extends DrawingProps {
  resolve?: ReturnType<typeof Color.useResolve>;
}

// Drag previews draw in the default ink outside the color library.
export const Paths = ({
  resolve,
  lines,
  drawOf,
  selected = NONE,
  draftInvalid = false,
}: PathsProps): ReactElement => {
  const id = useId().replaceAll(":", "");
  const lookOf = (ln: Line): Look => {
    if (ln.key === DRAFT && draftInvalid) {
      const error = "var(--pluto-error-z)";
      return { fill: undefined, stroke: error, label: error };
    }
    const fill = resolve?.(ln.color);
    if (fill != null) {
      const hex = color.hex(fill);
      return { fill, stroke: hex, label: hex };
    }
    return { fill, stroke: INK, label: TEXT };
  };
  const drawInto = (
    into: Passes,
    ln: Line,
    draw: Draw,
    { fill, stroke }: Look,
    d: string,
    radius: number,
    key: string,
  ): void => {
    if (!tubular(draw)) {
      into.paths.push(
        <Signal key={key} line={ln} stroke={draw} d={d} radius={radius} ink={stroke} />,
      );
      return;
    }
    const base = { d, fill: "none", strokeLinejoin: "round" as const };
    const core = CSS.BE("lines", "core");
    let tube = ln.width;
    if (draw === "jacketed") {
      tube = tubeWidth(ln.strokeWidth);
      into.jackets.push(
        <path key={key} {...base} stroke={stroke} strokeWidth={ln.width} />,
      );
      into.linings.push(
        <path key={key} {...base} className={core} strokeWidth={ln.width - 2 * WALL} />,
      );
    }
    into.walls.push(<path key={key} {...base} stroke={stroke} strokeWidth={tube} />);
    if (draw === "hose")
      into.ribs.push(
        <path
          key={key}
          d={Strokes.ribs(
            ln.drawn ?? ln.points,
            radius,
            tube / 2 - WALL,
            RIB * Math.sqrt(ln.strokeWidth / 2),
            [clearOf(ln.joint?.ends[0]), clearOf(ln.joint?.ends[1])],
          )}
          stroke={stroke}
          strokeWidth={1}
          opacity={RIB_STRENGTH}
        />,
      );
    into.cores.push(
      <path key={key} {...base} className={core} strokeWidth={tube - 2 * WALL} />,
    );
    if (fill != null) {
      const tint = joints.centerline(
        ln.drawn ?? ln.points,
        radius,
        ln.joint?.ends,
        true,
      );
      into.tints.push(
        <path
          key={key}
          {...base}
          d={tint}
          stroke={stroke}
          strokeWidth={tube - 2 * WALL}
        />,
      );
    }
    // The fillets and tapers of a line join into as few paths as paint the same.
    const shapes: Record<"jackets" | "linings" | "walls" | "cores", Shaped[]> = {
      jackets: [],
      linings: [],
      walls: [],
      cores: [],
    };
    ln.joint?.shapes.forEach(({ wall, bore, jacket }) => {
      shapes[jacket ? "jackets" : "walls"].push(shaped(wall));
      shapes[jacket ? "linings" : "cores"].push(shaped(bore));
    });
    const ground = CSS.BE("lines", "ground");
    for (const pass of ["jackets", "walls"] as const)
      Part.join(shapes[pass]).forEach(({ d }, i) =>
        into[pass].push(<path key={`${key}:${i}`} d={d} style={{ fill: stroke }} />),
      );
    Part.join(shapes.linings).forEach(({ d }, i) =>
      into.linings.push(<path key={`${key}:${i}`} d={d} className={ground} />),
    );
    Part.join(shapes.cores).forEach(({ d }, i) => {
      into.cores.push(<path key={`${key}:${i}`} d={d} className={ground} />);
      if (fill != null)
        into.tints.push(<path key={`${key}:${i}`} d={d} style={{ fill: stroke }} />);
    });
    if (ln.fittings == null) return;
    const { walls, over } = fittings.paint(ln.fittings, ln.points, ln.width / 2);
    walls.forEach((d, i) =>
      into.walls.push(
        <path key={`${key}:fitting:${i}`} d={d} style={{ fill: stroke }} />,
      ),
    );
    over.forEach(({ paint, d }, i) =>
      into.over.push(
        paint === "color" ? (
          <path key={`${key}:fitting:${i}`} d={d} style={{ fill: stroke }} />
        ) : (
          <path key={`${key}:fitting:${i}`} d={d} className={ground} />
        ),
      ),
    );
  };
  const render = (p: Passes): ReactElement => (
    <>
      <g>{p.jackets}</g>
      <g>{p.linings}</g>
      <g>{p.walls}</g>
      <g>{p.cores}</g>
      <g opacity={TINT}>{p.tints}</g>
      <g>{p.ribs}</g>
      <g>{p.paths}</g>
      <g>{p.over}</g>
    </>
  );
  const drawnOf = ({ line: ln, draw, look, selected: isSelected }: Input): Drawn => {
    // Signal lines turn on the corners of a tube of their stroke width.
    const radius = cornerRadius(tubular(draw) ? ln.width : tubeWidth(ln.strokeWidth));
    const d = joints.centerline(ln.drawn ?? ln.points, radius, ln.joint?.ends);
    const passes = newPasses();
    drawInto(passes, ln, draw, look, d, radius, ln.key);
    // A line draws the marks of the walls it passes through over every line, and a
    // wire whose mark another wire draws draws none.
    ln.wallCrossings?.forEach((crossing, i) => {
      if (crossing.pins == null) return;
      passes.over.push(
        <WallMark
          key={`${ln.key}:wall:${i}`}
          crossing={crossing}
          half={ln.width / 2}
          pins={crossing.pins}
        />,
      );
    });
    const labels = ln.labels.map((label, i) => (
      <text
        key={`${ln.key}:${i}`}
        x={label.at.x}
        y={label.at.y}
        transform={
          label.angle === 0
            ? undefined
            : `rotate(${label.angle} ${label.at.x} ${label.at.y})`
        }
        style={{ fill: look.label, fontSize: label.size }}
        className={CSS.BE("lines", "label")}
      >
        {label.text}
      </text>
    ));
    const highlight = isSelected ? (
      <path
        key={ln.key}
        d={d}
        fill="none"
        className={CSS.BE("lines", "highlight")}
        strokeWidth={ln.width + 2 * HALO}
      />
    ) : null;
    const drawn: Drawn = {
      line: ln,
      draw,
      look,
      selected: isSelected,
      passes,
      highlight,
      labels,
      cuts: [],
      clip: null,
      bridge: null,
    };
    if (ln.bridges.length === 0) return drawn;
    drawn.cuts = ln.bridges.map((b) => joints.bridge(ln, b));
    const clipID = `${id}-clip-${ln.key}`;
    drawn.clip = (
      <clipPath key={ln.key} id={clipID} clipPathUnits="userSpaceOnUse">
        <path d={drawn.cuts.join("")} shapeRendering="crispEdges" />
      </clipPath>
    );
    const top = newPasses();
    drawInto(top, ln, draw, look, d, radius, `${ln.key}:bridge`);
    drawn.bridge = (
      <g key={ln.key} clipPath={`url(#${clipID})`}>
        {render(top)}
      </g>
    );
    return drawn;
  };
  // Reusing the elements of an unchanged line lets React skip it, so a drag draws only
  // the lines that moved.
  const all = useMemoEach(
    lines.map((ln) => ({
      line: ln,
      draw: drawOf(ln.variant),
      look: lookOf(ln),
      selected: selected.has(ln.key),
    })),
    keyOf,
    sameInput,
    drawnOf,
  );
  const main = newPasses();
  const highlights: ReactElement[] = [];
  const cuts: string[] = [];
  const clips: ReactElement[] = [];
  const bridges: ReactElement[] = [];
  const labels: ReactElement[] = [];
  for (const dr of all) {
    main.jackets.push(...dr.passes.jackets);
    main.linings.push(...dr.passes.linings);
    main.walls.push(...dr.passes.walls);
    main.cores.push(...dr.passes.cores);
    main.tints.push(...dr.passes.tints);
    main.ribs.push(...dr.passes.ribs);
    main.paths.push(...dr.passes.paths);
    main.over.push(...dr.passes.over);
    labels.push(...dr.labels);
    if (dr.highlight != null) highlights.push(dr.highlight);
    if (dr.clip != null) clips.push(dr.clip);
    if (dr.bridge != null) bridges.push(dr.bridge);
    cuts.push(...dr.cuts);
  }
  const maskID = `${id}-mask`;
  return (
    <>
      <defs>
        {cuts.length > 0 && (
          <mask
            id={maskID}
            maskUnits="userSpaceOnUse"
            x={-1e5}
            y={-1e5}
            width={2e5}
            height={2e5}
          >
            <rect x={-1e5} y={-1e5} width={2e5} height={2e5} fill="white" />
            <path d={cuts.join("")} fill="black" shapeRendering="crispEdges" />
          </mask>
        )}
        {clips}
      </defs>
      <g>{highlights}</g>
      <g mask={cuts.length > 0 ? `url(#${maskID})` : undefined}>{render(main)}</g>
      {bridges}
      <g>{labels}</g>
    </>
  );
};
