// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { Theming } from "@synnaxlabs/lyra/theming";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Primitive } from "@/schematic/node/common/primitive";

interface RenderProps extends Omit<
  schematic.PolygonNodeConfig,
  "variant" | "label" | "places" | "scale" | "strokeColor" | "fillColor"
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  className?: string;
}

const padding = (strokeWidth: number): number => 2 * (strokeWidth + 1);

/** @returns the side length of a polygon whose drawn width is width. */
export const sideLengthOfWidth = (
  width: number,
  numSides: number,
  strokeWidth: number = Border.DEFAULT_STROKE_WIDTH,
): number =>
  Math.max(
    1,
    Math.round(
      (width / Primitive.BASE_SCALE - padding(strokeWidth)) *
        Math.sin(Math.PI / numSides),
    ),
  );

const calculatePolygonVertices = (
  numSides: number,
  sideLength: number,
  rotationDeg: number = 0,
  padding: number = 4,
): Array<{ x: number; y: number }> => {
  const angleStep = (2 * Math.PI) / numSides;
  const rotationRad = (rotationDeg * Math.PI) / 180;
  const radius = sideLength / (2 * Math.sin(Math.PI / numSides));
  const center = radius + padding / 2;

  return Array.from({ length: numSides }).map((_, i) => {
    const angle = angleStep * i + rotationRad - Math.PI / 2;
    return {
      x: center + radius * Math.cos(angle),
      y: center + radius * Math.sin(angle),
    };
  });
};

const generateRoundedPolygonPath = (
  vertices: { x: number; y: number }[],
  sideLength: number,
  borderRadius: number,
): string => {
  const path: string[] = [];
  const r = Math.min(borderRadius, sideLength / 2);

  const len = vertices.length;
  if (len < 3 || r <= 0)
    return `M ${vertices.map((v) => `${v.x},${v.y}`).join(" L ")} Z`;

  for (let i = 0; i < len; i++) {
    const prev = vertices[(i - 1 + len) % len];
    const curr = vertices[i];
    const next = vertices[(i + 1) % len];

    const dx1 = curr.x - prev.x;
    const dy1 = curr.y - prev.y;
    const dx2 = next.x - curr.x;
    const dy2 = next.y - curr.y;

    const len1 = Math.hypot(dx1, dy1);
    const len2 = Math.hypot(dx2, dy2);

    const offset1 = r / len1;
    const offset2 = r / len2;

    const p1x = curr.x - dx1 * offset1;
    const p1y = curr.y - dy1 * offset1;
    const p2x = curr.x + dx2 * offset2;
    const p2y = curr.y + dy2 * offset2;

    if (i === 0) path.push(`M ${p1x},${p1y}`);
    else path.push(`L ${p1x},${p1y}`);

    path.push(`Q ${curr.x},${curr.y} ${p2x},${p2y}`);
  }

  path.push("Z");
  return path.join(" ");
};

/** @returns the fill a polygon paints while its fill color is absent. */
export const fillFallback = (theme: Theming.Theme): color.Color => theme.colors.gray.l1;

// The CSS form of fillFallback. A drag preview renders outside the theme provider, so
// the polygon cannot read the theme.
const FILL_FALLBACK = "var(--pluto-gray-l1)";

export const Polygon = ({
  numSides,
  sideLength,
  rotation = 0,
  strokeColor,
  fillColor,
  className,
  borderRadius,
  strokeWidth = Border.DEFAULT_STROKE_WIDTH,
}: RenderProps): ReactElement => {
  const pad = padding(strokeWidth);
  const vertices = calculatePolygonVertices(numSides, sideLength, rotation, pad);
  const path = generateRoundedPolygonPath(vertices, sideLength, borderRadius ?? 0);
  const size = 2 * (sideLength / (2 * Math.sin(Math.PI / numSides))) + pad;
  return (
    <Primitive.Div className={CSS.cls(className, CSS.B("polygon"))}>
      <Primitive.SVG
        dimensions={{ width: size, height: size }}
        strokeColor={strokeColor}
      >
        <Primitive.Path
          d={path}
          fill={color.cssString(fillColor) ?? FILL_FALLBACK}
          strokeWidth={strokeWidth}
        />
      </Primitive.SVG>
    </Primitive.Div>
  );
};
