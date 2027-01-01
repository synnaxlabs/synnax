// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";

interface RenderProps extends Omit<
  schematic.CircleNodeConfig,
  "variant" | "label" | "scale" | "strokeColor" | "fillColor"
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  className?: string;
}

const padding = (strokeWidth: number): number => strokeWidth + 1;

/** @returns the radius of a circle whose drawn width is width. */
export const radiusOfWidth = (
  width: number,
  strokeWidth: number = Border.DEFAULT_STROKE_WIDTH,
): number =>
  Math.max(1, Math.round(width / (2 * Primitive.BASE_SCALE) - padding(strokeWidth)));

export const Circle = ({
  radius,
  strokeColor,
  fillColor,
  className,
  strokeWidth = Border.DEFAULT_STROKE_WIDTH,
}: RenderProps): ReactElement => {
  const pad = padding(strokeWidth);
  const diameter = radius * 2;
  const width = diameter + 2 * pad;
  const height = diameter + 2 * pad;
  const dimensions = { width, height };
  return (
    <Primitive.Div className={CSS.cls(className, CSS.B("circle-shape"))}>
      <Handle.Boundary orientation="left" refreshDeps={radius}>
        <Handle.Handle
          location="top"
          orientation="left"
          left={50}
          top={(pad / height) * 100}
          id="1"
        />
        <Handle.Handle
          location="bottom"
          orientation="left"
          left={50}
          top={((height - pad) / height) * 100}
          id="2"
        />
        <Handle.Handle
          location="left"
          orientation="left"
          left={(pad / width) * 100}
          top={50}
          id="3"
        />
        <Handle.Handle
          location="right"
          orientation="left"
          left={((width - pad) / width) * 100}
          top={50}
          id="4"
        />
      </Handle.Boundary>
      <Primitive.SVG dimensions={dimensions} strokeColor={strokeColor}>
        <Primitive.Circle
          cx={width / 2}
          cy={height / 2}
          r={radius}
          strokeWidth={strokeWidth}
          fill={color.cssString(fillColor) ?? "none"}
        />
      </Primitive.SVG>
    </Primitive.Div>
  );
};
