// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { dimensions } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { Region } from "@/schematic/node/common/region";
import { createOutlineSpec, isOutline } from "@/schematic/node/groupBox/outline";
import { useTrace } from "@/schematic/node/groupBox/trace";
import { Symbol } from "@/schematic/symbol";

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
  /** nodeKey is the key of the container, whose custom outline the schematic's lines
   * read as it draws. */
  nodeKey?: string;
}

/**
 * Wall draws the wall of a container at its size. A built-in outline draws for that
 * size, and a custom outline stretches to it, with its strokes at their own width. A
 * missing outline draws the box. It traces what a custom outline draws for the lines
 * that cross it.
 */
export const Wall = ({ wall, nodeKey }: WallProps): ReactElement => {
  const { spec, builtin } = useDrawn(wall);
  const paints = Custom.usePaints(builtin ? undefined : spec, NO_VALUES);
  const setDrawing = Custom.useRender({ spec, paints, builtin });
  const svgRef = useRef<SVGSVGElement>(null);
  useTrace(nodeKey, svgRef, spec, wall.outline.type === "custom" && spec != null);
  const { width, height } = wall.dimensions;
  const drawn = spec == null ? null : Region.measure(spec.drawing.markup);
  return (
    <svg
      ref={svgRef}
      className={CSS.BE("group-box", "wall")}
      width={width}
      height={height}
      viewBox={dimensions.svgViewBox(drawn ?? wall.dimensions)}
      preserveAspectRatio="none"
    >
      <g ref={setDrawing} />
    </svg>
  );
};
