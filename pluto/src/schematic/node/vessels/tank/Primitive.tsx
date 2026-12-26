// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/tank/tank.css";

import type { schematic } from "@synnaxlabs/client";
import { box, color, xy } from "@synnaxlabs/x";
import { useNodeId } from "@xyflow/react";
import {
  type CSSProperties,
  type ReactElement,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Nozzle } from "@/schematic/node/vessels/nozzle";
import { outlineOf, placed, pointOf } from "@/schematic/node/vessels/tank/nozzles";
import {
  cuts,
  floor,
  type Pipe,
  stand,
  type Support,
} from "@/schematic/node/vessels/tank/supports";
import {
  body,
  contents,
  cssRadius,
  frame,
  inset,
  length,
  ring,
} from "@/schematic/node/vessels/tank/wall";
import { port } from "@/schematic/port";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;

type GeometryProps = Partial<
  Pick<
    schematic.TankNodeConfig,
    | "dimensions"
    | "jacketCoverage"
    | "borderRadius"
    | "ends"
    | "shape"
    | "heads"
    | "supports"
    | "nozzles"
  >
>;

export interface DrawingProps {
  geometry: Geometry;
  /** live is true while a canvas below the drawing paints the tank's level. */
  live?: boolean;
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  /**
   * tint is the opacity of the medium in the interior. It draws in the wall's color
   * over an opaque ground, as the bore of a line does.
   */
  tint?: number;
  /** preview draws the tank alone, with no handles, in a box that holds all of its
   * drawing, so a host can scale it to fit. */
  preview?: boolean;
}

/** FAR reaches past any support, so a mask from it holds the whole stand. */
const FAR = 1e5;
const EVERYWHERE = `M${-FAR},${-FAR}H${FAR}V${FAR}H${-FAR}Z`;

interface StandProps {
  supports: Support[];
  /** outline is the vessel's outer edge, which hides what stands behind it. */
  outline: string;
  /** pipes are the bands where pipes leave the vessel, which pass in front. */
  pipes: string;
}

/** Stand draws what a vessel stands or hangs on, behind the vessel and its pipes. */
const Stand = ({ supports, outline, pipes }: StandProps): ReactElement | null => {
  const id = `${useId().replaceAll(":", "")}-stand`;
  if (supports.length === 0) return null;
  return (
    <>
      <defs>
        {/* A mask's shapes take the stroke of the symbol around it, and a light stroke
            in a mask shows the supports along the outline and each pipe's band. */}
        <mask
          id={id}
          maskUnits="userSpaceOnUse"
          x={-FAR}
          y={-FAR}
          width={2 * FAR}
          height={2 * FAR}
          stroke="none"
        >
          <path d={EVERYWHERE} fill="white" />
          <path d={outline + pipes} fill="black" />
        </mask>
      </defs>
      <g className={CSS.BE("tank", "stand")} mask={`url(#${id})`}>
        {supports.map((support, i) => (
          <g key={i} className={CSS.BE("tank", "support")}>
            {support.map(({ look, d, lit }, j) => (
              <g key={j}>
                <path
                  className={CSS.cls(
                    CSS.BE("tank", "steel"),
                    CSS.BEM("tank", "steel", look),
                  )}
                  d={d}
                />
                {lit != null && <path className={CSS.BE("tank", "lit")} d={lit} />}
              </g>
            ))}
          </g>
        ))}
      </g>
    </>
  );
};

/** Port is a handle on the wall where a pipe can enter the tank. */
interface Port {
  id: string;
  nozzle: schematic.Nozzle;
  /** at is where the nozzle meets the outer edge of the wall, in pixels from the
   * tank's top left, kept a pixel inside the box. */
  at: xy.XY;
}

/** INSET is how far inside its box a handle on the edge of the box sits, in pixels. */
const INSET = 1;

/** MARGIN is the room a preview keeps around its drawing for strokes, in pixels. */
const MARGIN = 1;

export const useGeometry = ({
  dimensions = Border.DEFAULT_DIMENSIONS,
  borderRadius = Border.DEFAULT_RADIUS,
  jacketCoverage,
  ends,
  shape,
  heads,
  supports,
  nozzles,
}: GeometryProps) => {
  const node = useNodeId();
  const held = Handle.useHeld(node);

  const look = Handle.useEnds(ends);
  const { width, height } = dimensions;
  const outer = outlineOf({ dimensions, shape, heads, borderRadius, jacketCoverage });
  const radiusCSS = cssRadius(outer);
  const below = floor(shape, supports);
  // A handle sits at a percent of the node's box, which holds the supports below the
  // tank.
  const toNode = height / (height + below);
  const ports: Port[] = Object.entries(placed(nozzles))
    .filter(([, nozzle]) => jacketCoverage == null || nozzle.edge !== "top")
    .map(([id, nozzle]) => {
      const { x, y } = pointOf(dimensions, outer, nozzle);
      return {
        id,
        nozzle,
        at: {
          x: Math.min(Math.max(x, INSET), width - INSET),
          y: Math.min(Math.max(y, INSET), height - INSET),
        },
      };
    });
  const middle = inset(outer, WALL / 2);
  const drawn = ports.flatMap(({ id, nozzle, at: point }) => {
    const line = held.get(id);
    const blind =
      line == null &&
      nozzle.blind &&
      (held.size === 0 ||
        !ports.some((p) => held.has(p.id) && port.samePoint(p.at, point)));
    if (line?.tube == null && !blind) return [];
    const { edge, at } = nozzle;
    const along = at * length(dimensions, edge);
    const where = frame(dimensions, middle, WALL, edge, along);
    const flanged = (nozzle.ends ?? look) === "flanged";
    const tube = line?.tube ?? Nozzle.BLIND;
    const opening = Nozzle.opening(where, tube, WALL, 1, { flanged, blind });
    // The pipe and its look begin at the face of the nozzle's neck.
    const start = xy.translate(where.at, xy.scale(where.out, opening.start));
    const stub =
      opening.stub == null
        ? undefined
        : {
            width: opening.stub.width,
            tip: xy.translate(where.at, xy.scale(where.out, opening.stub.reach)),
          };
    return [{ id, opening, start, stub }];
  });
  const openings = drawn.map(({ opening }) => opening);
  const covers = openings.flatMap((o) => o.covers);
  const stubs = new Map(
    drawn.flatMap(({ id, stub }) => (stub == null ? [] : [[id, stub]])),
  );

  const outline = body(outer, dimensions);
  const pipes = ports.flatMap(({ id, nozzle, at }): Pipe[] => {
    const line = held.get(id);
    const side = nozzle.edge;
    if (line != null) return [{ side, at, width: line.tube?.width }];
    const stub = stubs.get(id);
    if (stub == null) return [];
    const { tip } = stub;
    const length = {
      top: at.y - tip.y,
      bottom: tip.y - at.y,
      left: at.x - tip.x,
      right: tip.x - at.x,
    }[side];
    return [{ side, at, width: stub.width, length }];
  });
  const supported = stand({ dimensions, corners: outer, shape, supports, pipes });
  return {
    openings,
    covers,
    // The wall and its covers wind clockwise. One path paints a translucent fill
    // once, including the pixels where a neck meets the wall.
    coverPath: covers.map((c) => c.d).join(""),
    drawn,
    outer,
    dimensions,
    outline,
    supported,
    pipes,
    radiusCSS,
    below,
    ports,
    toNode,
  };
};

export type Geometry = ReturnType<typeof useGeometry>;

export const Drawing = ({
  geometry,
  strokeColor,
  fillColor,
  preview = false,
  live = false,
  tint,
}: DrawingProps): ReactElement => {
  const {
    openings,
    coverPath,
    drawn,
    outer,
    dimensions,
    outline,
    supported,
    pipes,
    radiusCSS,
    below,
    ports,
    toNode,
  } = geometry;
  const { width, height } = dimensions;
  const wallRef = useRef<SVGSVGElement>(null);
  Handle.useReportStarts(wallRef, new Map(drawn.map(({ id, start }) => [id, start])));
  const fillCSS = color.cssString(fillColor);
  const interior = outline + coverPath;
  // Lugs reach past the sides and leave the node's box as it is, so a change to the
  // supports reads them again.
  const ref = useRef<HTMLDivElement>(null);
  Keepout.useRemeasure(
    ref,
    supported.map((support) => support.map(({ d }) => d).join()).join(),
  );
  // A preview fits its box to all of its drawing, as supports and blind nozzles reach
  // past the tank's box. Until it measures, it shows the box and what stands below it.
  const drawingRef = useRef<SVGGElement>(null);
  const [measured, setMeasured] = useState<box.Box | null>(null);
  useLayoutEffect(() => {
    const g = drawingRef.current;
    if (!preview || g == null || typeof g.getBBox !== "function") return;
    const { x, y, width: w, height: h } = g.getBBox();
    const next = box.construct(x - MARGIN, y - MARGIN, w + 2 * MARGIN, h + 2 * MARGIN);
    setMeasured((prev) => (prev != null && box.equals(prev, next) ? prev : next));
  });
  const drawing = (
    <>
      <Stand supports={supported} outline={interior} pipes={cuts(pipes)} />
      <Nozzle.Openings
        openings={openings}
        live={live}
        body={
          <>
            {fillCSS != null && (
              <path className={CSS.BE("tank", "body")} d={interior} fill={fillCSS} />
            )}
            {tint != null && (
              <>
                <path
                  className={CSS.BE("tank", "body")}
                  d={interior}
                  fill="var(--pluto-gray-l0)"
                />
                <path
                  className={CSS.BE("tank", "body")}
                  d={interior}
                  fill="var(--pluto-symbol-display)"
                  fillOpacity={tint}
                />
              </>
            )}
            <path className={CSS.BE("tank", "tint")} d={outline} />
          </>
        }
        strokeWidth={WALL}
        contents={contents(outer, dimensions, WALL)}
      >
        <path
          className={CSS.BE("tank", "ring")}
          d={ring(outer, dimensions, WALL)}
          fillRule="evenodd"
        />
      </Nozzle.Openings>
    </>
  );
  const symbolColor = color.rgbaString(strokeColor);
  if (preview) {
    const f = measured ?? box.construct(0, 0, width, height + below);
    return (
      <Primitive.Div
        className={CSS.cls(CSS.B("tank"), CSS.symbolColored)}
        style={{ [Primitive.SYMBOL_COLOR]: symbolColor }}
      >
        <svg
          className={CSS.BE("tank", "drawing")}
          viewBox={`${box.left(f)} ${box.top(f)} ${box.width(f)} ${box.height(f)}`}
          width={box.width(f)}
          height={box.height(f)}
        >
          <g ref={drawingRef}>{drawing}</g>
        </svg>
      </Primitive.Div>
    );
  }
  const refreshDeps = `${width} ${height} ${radiusCSS} ${below} ${ports
    .map(({ id, at }) => `${id}:${at.x},${at.y}`)
    .join(" ")}`;
  const style: CSSProperties = {
    width,
    height,
    // The radius keeps presses inside the wall.
    borderRadius: radiusCSS,
    // The node's box grows down to hold the tank's supports, and keeps its top left.
    marginBottom: below > 0 ? below : undefined,
    [Primitive.SYMBOL_COLOR]: symbolColor,
  };
  return (
    <Primitive.Div
      ref={ref}
      className={CSS.cls(CSS.B("tank"), CSS.symbolColored)}
      style={style}
    >
      <svg
        ref={wallRef}
        className={CSS.BE("tank", "wall")}
        viewBox={`0 0 ${width} ${height}`}
      >
        {drawing}
      </svg>
      <Handle.Boundary refreshDeps={refreshDeps} orientation="left">
        {ports.map(({ id, nozzle, at }) => (
          <Handle.Handle
            key={id}
            location={nozzle.edge}
            orientation="left"
            left={Border.pixelToPercent(at.x, width)}
            top={Border.pixelToPercent(at.y, height) * toNode}
            id={id}
            isConnectableEnd={false}
          />
        ))}
      </Handle.Boundary>
    </Primitive.Div>
  );
};
