// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, dimensions, type xy } from "@synnaxlabs/x";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { Region } from "@/schematic/node/common/region";
import { createOutlineSpec, isOutline } from "@/schematic/node/groupBox/outline";
import { shapesOf } from "@/schematic/node/groupBox/shapes";
import { useTrace } from "@/schematic/node/groupBox/trace";
import { Symbol } from "@/schematic/symbol";
import { Backdrop } from "@/vis/backdrop";

/** NO_VALUES reads every state of an outline with no source, so it draws its rest. */
const NO_VALUES: Custom.StateValues = new Map();

interface Drawn {
  spec?: schematic.symbol.Spec;
  builtin: boolean;
}

// useDrawn returns the spec that draws the outline of wall at its size, or no spec
// while a custom outline loads, and for a missing one or a built-in that is no
// outline, which then draw the box.
const useDrawn = ({ outline, dimensions: dims, kind }: schematic.Wall): Drawn => {
  const custom = Symbol.useResolved(outline.type === "custom" ? outline.key : null);
  if (outline.type === "builtin" && isOutline(outline.name))
    return { spec: createOutlineSpec(outline.name, dims, kind), builtin: true };
  if (outline.type === "custom" && custom.symbol != null)
    return { spec: custom.symbol.data, builtin: false };
  if (outline.type === "custom" && !custom.missing && !custom.failed)
    return { builtin: false };
  return { spec: createOutlineSpec("outline_box", dims, kind), builtin: true };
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

type FaceShape = Backdrop.UseProps["shapes"][number];

/** BACKED marks a shape whose fill the canvas draws, so the wall draws only its
 * stroke. */
const BACKED = CSS.BE("group-box", "backed");

/** FACE_STEP is the longest segment of a face's edge, in pixels of the container. The
 * edge runs under the wall's stroke, so it needs less detail than the stroke. */
const FACE_STEP = 4;

// fillOf returns the fill that el paints as the page resolves it, or null for none. A
// gradient or pattern fill is none, so it stays in the wall.
const fillOf = (el: SVGGeometryElement): color.Color | null => {
  const style = getComputedStyle(el);
  if (style.fill === "none" || style.fill.startsWith("url(")) return null;
  const [r, g, b, a] = color.construct(style.fill);
  const alpha = Math.round(a * Number(style.fillOpacity) * Number(style.opacity));
  return alpha > 0 ? [r, g, b, alpha] : null;
};

// faceOf reads the fill of each shape that svg draws, in pixels of a container of dims,
// and marks each shape whose fill it reads, so the wall stops drawing that fill.
const faceOf = (svg: SVGSVGElement, dims: dimensions.Dimensions): FaceShape[] => {
  svg.querySelectorAll(`.${BACKED}`).forEach((el) => el.classList.remove(BACKED));
  const fills = new Map<SVGGeometryElement, color.Color>();
  const keep = (el: SVGGeometryElement): boolean => {
    const fill = fillOf(el);
    if (fill != null) fills.set(el, fill);
    return fill != null;
  };
  const drawn = shapesOf(svg, { keep, step: FACE_STEP });
  if (drawn == null) return [];
  const k = { x: dims.width / drawn.size.width, y: dims.height / drawn.size.height };
  const face: FaceShape[] = [];
  for (const { el, runs } of drawn.shapes) {
    const fill = fills.get(el);
    if (fill == null || runs.length === 0) continue;
    el.classList.add(BACKED);
    face.push({
      fill,
      runs: runs.map((run) => run.map(({ x, y }) => ({ x: x * k.x, y: y * k.y }))),
    });
  }
  return face;
};

interface FaceProps {
  nodeKey: string;
  box: box.Box;
  shapes: FaceShape[];
}

const Face = ({ nodeKey, box: b, shapes }: FaceProps): null => {
  Backdrop.use({ aetherKey: nodeKey, box: b, shapes });
  return null;
};

/**
 * Wall draws the wall of a container at its size. A built-in outline draws for that
 * size, and a custom outline stretches to it, with its strokes at their own width. A
 * missing outline draws the box. It traces what a custom outline draws for the lines
 * that cross it.
 */
export const Wall = ({ wall, nodeKey, position }: WallProps): ReactElement => {
  const { spec, builtin } = useDrawn(wall);
  const paints = Custom.usePaints(builtin ? undefined : spec, NO_VALUES);
  const setDrawing = Custom.useRender({ spec, paints, builtin });
  const theme = Theming.use();
  const svgRef = useRef<SVGSVGElement>(null);
  useTrace(nodeKey, svgRef, spec, wall.outline.type === "custom" && spec != null);
  const [face, setFace] = useState<FaceShape[]>([]);
  const { width, height } = wall.dimensions;
  const backed = nodeKey != null && position != null;
  // The face reads the fills as the page resolves them, so it reads again when the
  // drawing, its size, or the theme changes.
  useLayoutEffect(() => {
    if (backed && svgRef.current != null)
      setFace(faceOf(svgRef.current, { width, height }));
  }, [backed, spec, paints, width, height, theme]);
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
          shapes={face}
        />
      )}
    </>
  );
};
