// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { theme as baseTheme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, dimensions, type xy } from "@synnaxlabs/x";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { Region } from "@/schematic/node/common/region";
import { useDepth } from "@/schematic/node/groupBox/context";
import {
  createOutlineSpec,
  faceOf,
  type FaceShape,
  isOutline,
} from "@/schematic/node/groupBox/outline";
import { shapesOf } from "@/schematic/node/groupBox/shapes";
import { useTrace } from "@/schematic/node/groupBox/trace";
import { Symbol } from "@/schematic/symbol";
import { Backdrop } from "@/vis/backdrop";

/** NO_VALUES reads every state of an outline with no source, so it draws its rest. */
const NO_VALUES: Custom.StateValues = new Map();

interface Drawn {
  spec?: schematic.symbol.Spec;
  builtin: boolean;
  /** face holds the shapes that a built-in outline leaves to the canvas. */
  face: FaceShape[];
}

const NO_FACE: FaceShape[] = [];

// useDrawn returns the spec that draws the outline of wall at its size, or no spec
// while a custom outline loads, and for a missing one or a built-in that is no
// outline, which then draw the box. A backed built-in leaves its face to the canvas.
const useDrawn = (
  { outline, dimensions: dims, kind }: schematic.Wall,
  backed: boolean,
): Drawn => {
  const custom = Symbol.useResolved(outline.type === "custom" ? outline.key : null);
  if (outline.type === "builtin" && isOutline(outline.name))
    return {
      spec: createOutlineSpec(outline.name, dims, kind, backed),
      builtin: true,
      face: backed ? faceOf(outline.name, dims, kind) : NO_FACE,
    };
  if (outline.type === "custom" && custom.symbol != null)
    return { spec: custom.symbol.data, builtin: false, face: NO_FACE };
  if (outline.type === "custom" && !custom.missing && !custom.failed)
    return { builtin: false, face: NO_FACE };
  return {
    spec: createOutlineSpec("outline_box", dims, kind, backed),
    builtin: true,
    face: NO_FACE,
  };
};

export interface WallProps {
  wall: schematic.Wall;
  /**
   * nodeKey is the key of the container's node. It keys the container's face on the
   * canvas, and the schematic's lines read the trace of its custom outline by it.
   */
  nodeKey?: string;
  /**
   * position is where the container sits in its diagram. With it, the wall fills its
   * shapes on the diagram's lower canvas, under the levels and fills of its members,
   * and draws only their strokes itself.
   */
  position?: xy.XY;
}

type Shape = Backdrop.UseProps["shapes"][number];

/** BACKED marks a shape whose fill the canvas draws, so the wall draws only its
 * stroke. */
const BACKED = CSS.BE("group-box", "backed");

/** FACE_STEP is the longest segment of a face's edge, in pixels of the container. The
 * edge runs under the wall's stroke, so it needs less detail than the stroke. */
const FACE_STEP = 4;

/** GRAY matches the theme gray that a built-in outline fills with. */
const GRAY = /^var\(--pluto-gray-(l\d+)\)$/;

// inkOf returns the color of the theme gray that a built-in outline fills with.
const inkOf = (fill: string, t: baseTheme.Theme): color.Color => {
  const step = GRAY.exec(fill)?.[1];
  if (step == null || !(step in t.colors.gray))
    throw new Error(`${fill} is no gray of the theme`);
  return t.colors.gray[step as keyof baseTheme.Theme["colors"]["gray"]];
};

// fillOf returns the fill that el paints as the page resolves it, or null for none. A
// gradient, a pattern, or a color that color cannot read, such as an oklch() color, is
// none, so it stays in the wall.
const fillOf = (el: SVGGeometryElement): color.Color | null => {
  const style = getComputedStyle(el);
  const parsed = color.colorZ.safeParse(style.fill);
  if (!parsed.success) return null;
  const [r, g, b, a] = parsed.data;
  const alpha = Math.round(a * Number(style.fillOpacity) * Number(style.opacity));
  return alpha > 0 ? [r, g, b, alpha] : null;
};

/** Read is the face of a custom outline, in the units of its view box. */
interface Read {
  size: dimensions.Dimensions;
  shapes: Shape[];
}

const NO_READ: Read = { size: { width: 1, height: 1 }, shapes: [] };

// readFace reads the fill of each shape that svg draws, in the units of its view box,
// and marks each shape whose fill it reads, so the wall stops drawing that fill.
const readFace = (svg: SVGSVGElement): Read => {
  svg.querySelectorAll(`.${BACKED}`).forEach((el) => el.classList.remove(BACKED));
  const fills = new Map<SVGGeometryElement, color.Color>();
  const keep = (el: SVGGeometryElement): boolean => {
    const fill = fillOf(el);
    if (fill != null) fills.set(el, fill);
    return fill != null;
  };
  const drawn = shapesOf(svg, { keep, step: FACE_STEP });
  if (drawn == null) return NO_READ;
  const shapes: Shape[] = [];
  for (const { el, runs } of drawn.shapes) {
    const fill = fills.get(el);
    if (fill == null || runs.length === 0) continue;
    el.classList.add(BACKED);
    shapes.push({ fill, runs });
  }
  return { size: drawn.size, shapes };
};

// stretch scales the runs of shapes from a drawing of size to a container of dims.
const stretch = (
  shapes: Shape[],
  size: dimensions.Dimensions,
  dims: dimensions.Dimensions,
): Shape[] => {
  const k = { x: dims.width / size.width, y: dims.height / size.height };
  return shapes.map(({ fill, runs }) => ({
    fill,
    runs: runs.map((run) => run.map(({ x, y }) => ({ x: x * k.x, y: y * k.y }))),
  }));
};

interface FaceProps {
  nodeKey: string;
  box: box.Box;
  shapes: Shape[];
}

// A face draws under the faces of the containers that it holds.
const Face = ({ nodeKey, box: b, shapes }: FaceProps): null => {
  Backdrop.use({ aetherKey: nodeKey, box: b, shapes, order: useDepth(nodeKey) });
  return null;
};

/**
 * Wall draws the wall of a container at its size. A built-in outline draws for that
 * size, and a custom outline stretches to it, with its strokes at their own width. A
 * missing outline draws the box. It traces what a custom outline draws for the lines
 * that cross it.
 */
export const Wall = ({ wall, nodeKey, position }: WallProps): ReactElement => {
  const backed = nodeKey != null && position != null;
  const { spec, builtin, face } = useDrawn(wall, backed);
  const paints = Custom.usePaints(builtin ? undefined : spec, NO_VALUES);
  const setDrawing = Custom.useRender({ spec, paints, builtin });
  const theme = Theming.use();
  const svgRef = useRef<SVGSVGElement>(null);
  useTrace(nodeKey, svgRef, spec, wall.outline.type === "custom" && spec != null);
  const [read, setRead] = useState<Read>(NO_READ);
  const { width, height } = wall.dimensions;
  // A custom outline's face is read as the page resolves its fills, once for each
  // drawing, paint, and theme, and stretches with the container.
  useLayoutEffect(() => {
    if (backed && !builtin && svgRef.current != null) setRead(readFace(svgRef.current));
    else setRead(NO_READ);
  }, [backed, builtin, spec, paints, theme]);
  const shapes = builtin
    ? face.map(({ fill, runs }) => ({ fill: inkOf(fill, theme), runs }))
    : stretch(read.shapes, read.size, wall.dimensions);
  const drawn = spec == null ? null : Region.measure(spec.drawing.markup);
  return (
    <>
      <svg
        ref={svgRef}
        className={CSS.cls(Custom.DRAWING_CLASS, CSS.BE("group-box", "wall"))}
        width={width}
        height={height}
        viewBox={dimensions.svgViewBox(drawn ?? wall.dimensions)}
        preserveAspectRatio="none"
      >
        <g ref={setDrawing} />
      </svg>
      {backed && (
        <Face
          nodeKey={nodeKey}
          box={box.construct(position, wall.dimensions)}
          shapes={shapes}
        />
      )}
    </>
  );
};
