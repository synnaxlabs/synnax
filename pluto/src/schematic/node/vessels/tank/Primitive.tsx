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

/** clampRadius scales every radius down when two on one side overlap, as CSS does. */
const clampRadius = (r: border.Radius): border.Radius => {
  const { topLeft: tl, topRight: tr, bottomLeft: bl, bottomRight: br } = r;
  const scale = Math.min(
    1,
    100 / (tl.x + tr.x),
    100 / (bl.x + br.x),
    100 / (tl.y + bl.y),
    100 / (tr.y + br.y),
  );
  const s = (c: { x: number; y: number }) => ({ x: c.x * scale, y: c.y * scale });
  return { topLeft: s(tl), topRight: s(tr), bottomLeft: s(bl), bottomRight: s(br) };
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
  const detailedRadius = border.constructRadius(borderRadius);
  const hasCornerBoundaries = boxBorderRadius == null;
  const { width, height } = dimensions;
  const radiusCSS = Border.cssRadius(detailedRadius);
  const refreshDeps = `${width} ${height} ${radiusCSS}`;
  const leftOffset = Border.pixelToPercent(1, width);
  const rightOffset = 100 - leftOffset;
  const topOffset = Border.pixelToPercent(1, height);
  const bottomOffset = 100 - topOffset;
  const cssBorderRadius = boxBorderRadius ?? radiusCSS;
  const drawn = clampRadius(detailedRadius);
  const fillCSS = color.cssString(fillColor);
  const style: CSSProperties = {
    width,
    height,
    borderRadius: cssBorderRadius,
    [Primitive.SYMBOL_COLOR]: color.rgbaString(strokeColor),
    backgroundColor: fillCSS,
    borderWidth: strokeWidth,
  };
  return (
    <Primitive.Div
      className={CSS.cls(className, CSS.B("tank"), CSS.symbolColored)}
      style={style}
    >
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
