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
import { border, color } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { clamp, ring } from "@/schematic/node/vessels/tank/wall";

interface RenderProps extends Partial<
  Pick<schematic.TankNodeConfig, "dimensions" | "borderRadius">
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  className?: string;
  boxBorderRadius?: number;
  strokeWidth?: number;
}

/** NOZZLE is how far across the width a corner nozzle sits from its wall, in %. */
const NOZZLE = 25;

/**
 * depth returns how far the outline sits from the top or bottom edge at the corner
 * nozzles, in percent of the height, so a nozzle sits on the head of the vessel.
 */
const depth = ({ x, y }: { x: number; y: number }): number => {
  if (x <= NOZZLE) return 0;
  const u = (x - NOZZLE) / x;
  return y * (1 - Math.sqrt(1 - u * u));
};

export const Tank = ({
  className,
  dimensions = Border.DEFAULT_DIMENSIONS,
  borderRadius = Border.DEFAULT_RADIUS,
  boxBorderRadius,
  strokeColor,
  fillColor,
  strokeWidth = Border.DEFAULT_STROKE_WIDTH,
}: RenderProps): ReactElement => {
  const { width, height } = dimensions;
  const hasCornerBoundaries = boxBorderRadius == null;
  const detailedRadius =
    boxBorderRadius == null
      ? border.constructRadius(borderRadius)
      : border.constructRadius({
          x: Border.pixelToPercent(boxBorderRadius, width),
          y: Border.pixelToPercent(boxBorderRadius, height),
        });
  const radiusCSS = Border.cssRadius(detailedRadius);
  const refreshDeps = `${width} ${height} ${radiusCSS}`;
  const leftOffset = Border.pixelToPercent(1, width);
  const rightOffset = 100 - leftOffset;
  const topOffset = Border.pixelToPercent(1, height);
  const bottomOffset = 100 - topOffset;
  const drawn = clamp(detailedRadius);
  const style: CSSProperties = {
    width,
    height,
    // The radius keeps presses inside the wall.
    borderRadius: boxBorderRadius ?? radiusCSS,
    // A background, so a selected symbol's inset tint paints over it.
    backgroundColor: color.cssString(fillColor),
    [Primitive.SYMBOL_COLOR]: color.rgbaString(strokeColor),
  };
  return (
    <Primitive.Div
      className={CSS.cls(className, CSS.B("tank"), CSS.symbolColored)}
      style={style}
    >
      <svg className={CSS.BE("tank", "wall")} viewBox={`0 0 ${width} ${height}`}>
        <path
          className={CSS.BE("tank", "ring")}
          d={ring(detailedRadius, dimensions, strokeWidth)}
          fillRule="evenodd"
        />
      </svg>
      <Handle.Boundary refreshDeps={refreshDeps} orientation="left">
        <Handle.Handle
          location="top"
          orientation="left"
          left={50}
          top={topOffset}
          id="1"
        />
        {hasCornerBoundaries && (
          <>
            <Handle.Handle
              location="top"
              orientation="left"
              left={NOZZLE}
              top={Math.max(depth(drawn.topLeft), topOffset)}
              id="2"
            />
            <Handle.Handle
              location="top"
              orientation="left"
              left={100 - NOZZLE}
              top={Math.max(depth(drawn.topRight), topOffset)}
              id="3"
            />
          </>
        )}
        <Handle.Handle
          location="bottom"
          orientation="left"
          left={50}
          top={bottomOffset}
          id="4"
        />
        {hasCornerBoundaries && (
          <>
            <Handle.Handle
              location="bottom"
              orientation="left"
              left={NOZZLE}
              top={Math.min(100 - depth(drawn.bottomLeft), bottomOffset)}
              id="5"
            />
            <Handle.Handle
              location="bottom"
              orientation="left"
              left={100 - NOZZLE}
              top={Math.min(100 - depth(drawn.bottomRight), bottomOffset)}
              id="6"
            />
          </>
        )}
        <Handle.Handle
          location="left"
          orientation="left"
          left={leftOffset}
          top={50}
          id="7"
        />
        <Handle.Handle
          location="right"
          orientation="left"
          left={rightOffset}
          top={50}
          id="8"
        />
      </Handle.Boundary>
    </Primitive.Div>
  );
};
