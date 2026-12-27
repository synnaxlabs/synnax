// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/box/box.css";

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Sketch } from "@/schematic/node/common/sketch";

export interface BoxProps extends Partial<
  Pick<schematic.BoxNodeConfig, "dimensions" | "borderRadius" | "strokeWidth">
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  /** preview draws the box alone, with no handles, and with room around its edge. */
  preview?: boolean;
}

/** MARGIN is the room a preview keeps around the box, in pixels. */
const MARGIN = 1;

export const Box = ({
  dimensions: { width, height } = Border.DEFAULT_DIMENSIONS,
  borderRadius = Border.DEFAULT_BOX_RADIUS,
  strokeWidth: s = Border.DEFAULT_STROKE_WIDTH,
  strokeColor,
  fillColor,
  preview = false,
}: BoxProps): ReactElement => {
  const radius = Math.min(borderRadius, width / 2, height / 2);
  const outline = Sketch.box(0, width, 0, height, radius);
  // Like a CSS border, the outer edge keeps its corners at any stroke width.
  const inside = Sketch.box(s, width - s, s, height - s, Math.max(0, radius - s));
  const drawing = (
    <>
      {fillColor != null && (
        <path
          className={CSS.BE("box", "body")}
          d={outline}
          fill={color.cssString(fillColor)}
        />
      )}
      <path className={CSS.BE("box", "tint")} d={outline} />
      <path className={CSS.BE("box", "ring")} d={outline + inside} fillRule="evenodd" />
    </>
  );
  const className = CSS.cls(CSS.B("box"), CSS.symbolColored);
  const symbolColor = { [Primitive.SYMBOL_COLOR]: color.rgbaString(strokeColor) };
  if (preview) {
    const [w, h] = [width + 2 * MARGIN, height + 2 * MARGIN];
    return (
      <Primitive.Div className={className} style={symbolColor}>
        <svg viewBox={`${-MARGIN} ${-MARGIN} ${w} ${h}`} width={w} height={h}>
          {drawing}
        </svg>
      </Primitive.Div>
    );
  }
  // Each handle sits a pixel inside the edge of the box.
  const [x, y] = [Border.pixelToPercent(1, width), Border.pixelToPercent(1, height)];
  return (
    <Primitive.Div
      className={className}
      // The radius keeps presses inside the outline.
      style={{ width, height, borderRadius: radius, ...symbolColor }}
    >
      <svg className={CSS.BE("box", "drawing")} viewBox={`0 0 ${width} ${height}`}>
        {drawing}
      </svg>
      <Handle.Boundary refreshDeps={`${width} ${height}`} orientation="left">
        <Handle.Handle id="1" location="top" orientation="left" left={50} top={y} />
        <Handle.Handle
          id="4"
          location="bottom"
          orientation="left"
          left={50}
          top={100 - y}
        />
        <Handle.Handle id="7" location="left" orientation="left" left={x} top={50} />
        <Handle.Handle
          id="8"
          location="right"
          orientation="left"
          left={100 - x}
          top={50}
        />
      </Handle.Boundary>
    </Primitive.Div>
  );
};
