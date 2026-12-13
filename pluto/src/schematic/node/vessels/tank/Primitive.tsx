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
import { border, color, type location, xy } from "@synnaxlabs/x";
import { useNodeId } from "@xyflow/react";
import { type CSSProperties, type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Nozzle } from "@/schematic/node/vessels/nozzle";
import { clamp, frame, radii, ring } from "@/schematic/node/vessels/tank/wall";

interface RenderProps extends Partial<
  Pick<schematic.TankNodeConfig, "dimensions" | "borderRadius" | "ends">
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  className?: string;
  boxBorderRadius?: number;
  strokeWidth?: number;
}

/** NOZZLE is how far across the width a corner port sits from its wall, in %. */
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

/** Port is a handle on the wall where a pipe can enter the tank. */
interface Port {
  id: string;
  side: location.Outer;
  /** left and top place the handle, in percent of the tank's size. */
  left: number;
  top: number;
}

export const Tank = ({
  className,
  dimensions = Border.DEFAULT_DIMENSIONS,
  borderRadius = Border.DEFAULT_RADIUS,
  boxBorderRadius,
  strokeColor,
  fillColor,
  strokeWidth = Border.DEFAULT_STROKE_WIDTH,
  ends,
}: RenderProps): ReactElement => {
  const node = useNodeId();
  const held = Handle.useHeld(node);
  const wallRef = useRef<SVGSVGElement>(null);
  const flanged = Handle.useEnds(ends) === "flanged";
  const { width, height } = dimensions;
  const vessel = boxBorderRadius == null;
  const detailedRadius = vessel
    ? border.constructRadius(borderRadius)
    : border.constructRadius({
        x: Border.pixelToPercent(boxBorderRadius, width),
        y: Border.pixelToPercent(boxBorderRadius, height),
      });
  const radiusCSS = Border.cssRadius(detailedRadius);
  const refreshDeps = `${width} ${height} ${radiusCSS}`;
  const leftOffset = Border.pixelToPercent(1, width);
  const topOffset = Border.pixelToPercent(1, height);
  const drawn = clamp(detailedRadius);
  const wallRadii = radii(detailedRadius, dimensions, strokeWidth);
  // Corner nozzles sit on the heads of a vessel, and a box has none.
  const corner = (p: Port): Port[] => (vessel ? [p] : []);
  const ports: Port[] = [
    { id: "1", side: "top", left: 50, top: topOffset },
    ...corner({
      id: "2",
      side: "top",
      left: NOZZLE,
      top: Math.max(depth(drawn.topLeft), topOffset),
    }),
    ...corner({
      id: "3",
      side: "top",
      left: 100 - NOZZLE,
      top: Math.max(depth(drawn.topRight), topOffset),
    }),
    { id: "4", side: "bottom", left: 50, top: 100 - topOffset },
    ...corner({
      id: "5",
      side: "bottom",
      left: NOZZLE,
      top: Math.min(100 - depth(drawn.bottomLeft), 100 - topOffset),
    }),
    ...corner({
      id: "6",
      side: "bottom",
      left: 100 - NOZZLE,
      top: Math.min(100 - depth(drawn.bottomRight), 100 - topOffset),
    }),
    { id: "7", side: "left", left: leftOffset, top: 50 },
    { id: "8", side: "right", left: 100 - leftOffset, top: 50 },
  ];
  const nozzles = vessel
    ? ports.flatMap(({ id, side, left, top }) => {
        const tube = held.get(id)?.tube;
        if (tube == null) return [];
        const flat = side === "top" || side === "bottom";
        const along = flat ? (left / 100) * width : (top / 100) * height;
        const at = frame(dimensions, wallRadii, strokeWidth, side, along);
        const opening = Nozzle.opening(at, tube, strokeWidth, 1, flanged);
        // A pipe's look starts where the flange stands.
        const start = xy.translate(at.at, xy.scale(at.out, opening.start));
        return [{ id, opening, start }];
      })
    : [];
  const openings = nozzles.map(({ opening }) => opening);
  Handle.useReportStarts(wallRef, new Map(nozzles.map(({ id, start }) => [id, start])));
  const fillCSS = color.cssString(fillColor);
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
      <svg
        ref={wallRef}
        className={CSS.BE("tank", "wall")}
        viewBox={`0 0 ${width} ${height}`}
      >
        <path
          className={CSS.BE("tank", "ring")}
          d={ring(detailedRadius, dimensions, strokeWidth)}
          fillRule="evenodd"
        />
        <Nozzle.Openings openings={openings} fill={fillCSS} strokeWidth={strokeWidth} />
      </svg>
      <Handle.Boundary refreshDeps={refreshDeps} orientation="left">
        {ports.map(({ id, side, left, top }) => (
          <Handle.Handle
            key={id}
            location={side}
            orientation="left"
            left={left}
            top={top}
            id={id}
          />
        ))}
      </Handle.Boundary>
    </Primitive.Div>
  );
};
