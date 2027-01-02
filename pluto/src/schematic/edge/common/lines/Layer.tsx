// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/lines/Lines.css";

import type { color, schematic } from "@synnaxlabs/client";
import { useMemoEach } from "@synnaxlabs/lyra/memo";
import type { color as xcolor, xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer, type EdgesStore, useEdgesStore } from "@xyflow/react";
import { Fragment, type ReactElement, useId, useSyncExternalStore } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { useStore } from "@/schematic/edge/common/lines/context";
import { fittings } from "@/schematic/edge/common/lines/fittings";
import { Live } from "@/schematic/edge/common/lines/flow/Live";
import { offsets } from "@/schematic/edge/common/lines/flow/offsets";
import { joints } from "@/schematic/edge/common/lines/joints";
import {
  cornerRadius,
  type Line,
  tubeWidth,
} from "@/schematic/edge/common/lines/layout";
import {
  clearOf,
  inkOf,
  penWidth,
  Signal,
  TEXT,
  TubeMarks,
} from "@/schematic/edge/common/lines/signal";
import { DRAFT } from "@/schematic/edge/common/lines/store";
import { Strokes } from "@/schematic/edge/common/lines/strokes";
import type { walls } from "@/schematic/edge/common/lines/walls";
import type { Pen } from "@/schematic/edge/common/pen";
import { tubular } from "@/schematic/edge/spec";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { Part } from "@/schematic/node/common/part";
import { GroupBox } from "@/schematic/node/groupBox";
import { Bind } from "@/schematic/node/symbol/bind";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;

/** HALO is how far a selected line's halo reaches past each side of the line. */
const HALO = 3;

/** RIB is the spacing of the ribs across a hose. */
const RIB = 4;

/** RIB_STRENGTH is the opacity of a hose's ribs. */
const RIB_STRENGTH = 0.6;

const selectSelected = (s: EdgesStore): string =>
  s.edges
    .filter((e) => e.selected === true)
    .map((e) => e.id)
    .join(",");

interface Look {
  /** tinted is whether the bore of a tube shows its medium, in its walls' color. */
  tinted: boolean;
  stroke: string;
  /** label is the color of the line's label. */
  label: string;
  /** faded is whether the colors are faded. */
  faded: boolean;
}

type Passes = {
  wet: ReactElement[];
  flow: ReactElement[];
  jackets: ReactElement[];
  linings: ReactElement[];
  walls: ReactElement[];
  cores: ReactElement[];
  tints: ReactElement[];
  ribs: ReactElement[];
  paths: ReactElement[];
  /** over holds what draws over every line, such as the fittings at their ends. */
  over: ReactElement[];
};

/** COVERED are the strokes of a tube that another covers the middle of, from the lowest
 * up. The cores cover the walls. */
const COVERED = ["jackets", "linings", "walls"] as const;

const newPasses = (): Passes => ({
  wet: [],
  flow: [],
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
  edges?: schematic.Edge[];
}

/** Layer draws the lines of the schematic's store under its symbols. */
export const Layer = ({ edges }: LayerProps): ReactElement => {
  const store = useStore("Lines.Layer");
  const lines = useSyncExternalStore(store.subscribe, store.drawn);
  const draft = useSyncExternalStore(store.subscribeInput, store.draft);
  const guides = useSyncExternalStore(store.subscribeGuides, store.guides);
  const selected = useEdgesStore(selectSelected);
  const faded = Lens.useFadedKeys(lines.map(({ key }) => key));
  return (
    <EdgeLabelRenderer>
      <svg className={CSS.B("lines")}>
        <Drawing
          lines={lines}
          edges={edges}
          selected={new Set(selected.split(","))}
          faded={faded}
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
  /** faded holds the keys of the lines that draw faded. */
  faded?: Set<string>;
  /** draftInvalid draws the draft line in the error color. */
  draftInvalid?: boolean;
}

const NONE = new Set<string>();

interface WallMarkProps {
  crossing: walls.Crossing;
  /** half is half the width of the line. */
  half: number;
  pins: number[];
  faded: boolean;
}

/** WallMark draws the mark of a wall where a line passes through it, in a frame along
 * the line out of the container. */
const WallMark = ({
  crossing: { mark, at, out, depth },
  half,
  pins,
  faded,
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
        style={{ fill: shape.fill == null ? "none" : Lens.ink(shape.fill, faded) }}
        stroke={shape.stroke == null ? undefined : Lens.ink(shape.stroke, faded)}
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
  config?: schematic.EdgeConfig;
  offset: number;
  line: Line;
  look: Look;
  selected: boolean;
}

/** Drawn is what one line adds to a drawing. */
interface Drawn extends Input {
  /** passes holds the line's part of each tube pass. */
  passes: Passes;
  highlight: ReactElement | null;
  labels: ReactElement[];
  /** cuts are the patches the line's bridges cut out of the lines below. */
  cuts: xy.XY[][];
  clips: ReactElement[];
  bridge: ReactElement | null;
}

const keyOf = ({ line }: Input): string => line.key;

/** sameInput is true when a line draws the same as before. The store keeps a line's
 * identity while it stays the same. */
const sameInput = (a: Input, b: Input): boolean =>
  a.line === b.line &&
  a.config === b.config &&
  a.offset === b.offset &&
  a.selected === b.selected &&
  a.look.stroke === b.look.stroke &&
  a.look.label === b.look.label &&
  a.look.faded === b.look.faded &&
  a.look.tinted === b.look.tinted;

/**
 * Drawing draws lines into an SVG. It draws tubes in passes, so walls and tints never
 * double where tubes meet, and draws every other variant with its own path. Where lines
 * cross, the line on top bridges a gap in the line below.
 */
export const Drawing = (props: DrawingProps): ReactElement => {
  const refs = props.lines.map((ln) => ln.color);
  const values = Color.useValues(refs);
  const colors = new Map(refs.map((ref, i) => [ref, values[i]]));
  return <Paths {...props} resolve={(ref) => colors.get(ref)} />;
};

interface PathsProps extends DrawingProps {
  resolve?: (ref?: color.Ref) => xcolor.Color | undefined;
}

// Drag previews draw in the default ink outside the color library.
export const Paths = ({
  resolve,
  edges,
  lines,
  selected = NONE,
  faded = NONE,
  draftInvalid = false,
}: PathsProps): ReactElement => {
  const id = useId().replaceAll(":", "");
  const lookOf = (ln: Line): Look => {
    // Every copy of a label draws alike.
    const ink = ln.labels.at(0)?.look.color;
    if (ln.key === DRAFT && draftInvalid) {
      const error = "var(--pluto-error-z)";
      return { tinted: false, stroke: error, label: error, faded: false };
    }
    const isFaded = faded.has(ln.key);
    if (ln.draw === "vacuum")
      return {
        tinted: false,
        stroke: Lens.ink("var(--pluto-gray-l7)", isFaded),
        label: Lens.ink(ink ?? TEXT, isFaded),
        faded: isFaded,
      };
    const fill = resolve?.(ln.color);
    return {
      tinted: true,
      stroke: Lens.ink(fill ?? inkOf(ln.draw), isFaded),
      label: Lens.ink(ink ?? fill ?? TEXT, isFaded),
      faded: isFaded,
    };
  };
  const drawInto = (
    into: Passes,
    ln: Line,
    { tinted, stroke }: Look,
    d: string,
    radius: number,
    key: string,
  ): void => {
    const { draw } = ln;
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
    if (draw === "hydraulic" || draw === "pneumatic")
      into.ribs.push(
        <TubeMarks key={key} line={ln} radius={radius} kind={draw} ink={stroke} />,
      );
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
    if (tinted) {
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
      if (tinted)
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
      <g opacity={Flow.TINT.rest}>{p.tints}</g>
      {p.wet}
      <g>{p.paths}</g>
      {p.flow}
      <g>{p.ribs}</g>
      <g>{p.over}</g>
    </>
  );
  const drawnOf = (input: Input): Drawn => {
    const { line: ln, look, config, selected: isSelected } = input;
    const { draw } = ln;
    // Signal lines turn on the corners of a tube of their stroke width.
    const radius = cornerRadius(tubular(draw) ? ln.width : tubeWidth(ln.strokeWidth));
    const d = joints.centerline(ln.drawn ?? ln.points, radius, ln.joint?.ends);
    const passes = newPasses();
    let bridgeFlow: ReactElement | undefined;
    if (config == null) drawInto(passes, ln, look, d, radius, ln.key);
    else {
      const parts = newPasses();
      drawInto(parts, ln, { ...look, stroke: "currentColor" }, d, radius, ln.key);
      const uid = `${id}-line-${ln.key}`;
      const reference = (name: string): ReactElement => (
        <use key={`${ln.key}:${name}`} href={`#${uid}-${name}`} />
      );
      for (const name of Object.keys(parts) as (keyof Passes)[]) {
        if (parts[name].length === 0) continue;
        passes[name === "tints" ? "wet" : name].push(reference(name));
      }
      bridgeFlow = reference("flow");
      const width = tubular(draw)
        ? (draw === "jacketed" ? tubeWidth(ln.strokeWidth) : ln.width) - 2 * WALL
        : penWidth(draw, ln.strokeWidth);
      const ends = ln.joint?.ends;
      const path = joints.centerline(
        ln.drawn ?? ln.points,
        radius,
        ends == null
          ? undefined
          : [
              { ...ends[0], overlap: 0 },
              { ...ends[1], overlap: 0 },
            ],
        true,
      );
      passes.flow.push(
        <Live
          key={ln.key}
          id={uid}
          line={ln}
          config={config}
          ink={look.stroke}
          faded={look.faded}
          d={path}
          width={width}
          offset={input.offset}
          parts={parts}
        />,
      );
    }
    const top =
      ln.bridges.length > 0
        ? {
            ...passes,
            flow: bridgeFlow == null ? [] : [bridgeFlow],
            over: [...passes.over],
          }
        : null;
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
          faded={look.faded}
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
        style={{
          fill: look.label,
          fontSize: label.look.size,
          fontWeight: label.look.weight,
        }}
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
      ...input,
      passes,
      highlight,
      labels,
      cuts: [],
      clips: [],
      bridge: null,
    };
    if (top == null) return drawn;
    drawn.cuts = ln.bridges.map((b) => joints.bridge(ln, b));
    const covered = COVERED.filter((name) => top[name].length > 0);
    const rest = { ...top };
    for (const name of covered) rest[name] = [];
    const layers = [...covered.map((name) => top[name]), render(rest)];
    // Each stroke of a tube covers the middle of the one below it, so its patch reaches
    // 1 unit further. An edge of equal patches would show the stroke below, as it still
    // does faintly when a unit is less than a screen pixel. The lowest fits the cut, as
    // its soft edges would darken where it draws twice.
    const clipID = (i: number): string => `${id}-clip-${ln.key}-${i}`;
    drawn.clips = layers.map((_, i) => (
      <clipPath key={clipID(i)} id={clipID(i)} clipPathUnits="userSpaceOnUse">
        <path
          d={joints.cover(ln.bridges.map((b) => joints.bridge(ln, b, i)))}
          shapeRendering="crispEdges"
        />
      </clipPath>
    ));
    drawn.bridge = (
      <Fragment key={ln.key}>
        {layers.map((layer, i) => (
          <g key={i} clipPath={`url(#${clipID(i)})`}>
            {layer}
          </g>
        ))}
      </Fragment>
    );
    return drawn;
  };
  // Reusing the elements of an unchanged line lets React skip it, so a drag draws only
  // the lines that moved.
  const configs = new Map(
    edges
      ?.filter((e) => e.config.states.some(Bind.sourced))
      .map((e) => [e.key, e.config]),
  );
  const distance = offsets(lines, configs);
  const all = useMemoEach(
    lines.map((ln) => ({
      line: ln,
      config: configs.get(ln.key),
      offset: distance.get(ln.key) ?? 0,
      look: lookOf(ln),
      selected: selected.has(ln.key),
    })),
    keyOf,
    sameInput,
    drawnOf,
  );
  const main = newPasses();
  const highlights: ReactElement[] = [];
  const cuts: xy.XY[][] = [];
  const clips: ReactElement[] = [];
  const bridges: ReactElement[] = [];
  const labels: ReactElement[] = [];
  for (const dr of all) {
    main.wet.push(...dr.passes.wet);
    main.flow.push(...dr.passes.flow);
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
    clips.push(...dr.clips);
    if (dr.bridge != null) bridges.push(dr.bridge);
    cuts.push(...dr.cuts);
  }
  const gapsID = `${id}-gaps`;
  return (
    <>
      <defs>
        {cuts.length > 0 && (
          <clipPath id={gapsID}>
            <path
              d={`M-100000,-100000H100000V100000H-100000Z${joints.cover(cuts)}`}
              clipRule="evenodd"
            />
          </clipPath>
        )}
        {clips}
      </defs>
      <g>{highlights}</g>
      <g clipPath={cuts.length > 0 ? `url(#${gapsID})` : undefined}>{render(main)}</g>
      {bridges}
      <g>{labels}</g>
    </>
  );
};
