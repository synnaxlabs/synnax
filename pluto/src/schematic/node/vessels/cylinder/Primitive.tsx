// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { border, color, type location, type xy } from "@synnaxlabs/x";
import { useNodeId } from "@xyflow/react";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Nozzle } from "@/schematic/node/vessels/nozzle";

/** STROKE_WIDTH is the width of the cylinder's wall, in screen pixels. */
const STROKE_WIDTH = 2;

interface RenderProps extends Partial<
  Pick<
    schematic.CylinderNodeConfig,
    "dimensions" | "borderRadius" | "orientation" | "scale"
  >
> {
  strokeColor?: color.Crude;
  fillColor?: color.Crude;
  className?: string;
}

/** The drawing's path is in a box of this size, scaled to the cylinder's size. */
const VIEW = { width: 66, height: 180 };

/** Port is where a pipe can enter the cylinder, in the units of the path's box. */
interface Port {
  side: location.Outer;
  at: xy.XY;
  /** dome is true for the port on the round top of the valve. */
  dome?: boolean;
}

const PORTS: Record<string, Port> = {
  "1": { side: "top", at: { x: 33, y: 3.57 }, dome: true },
  "2": { side: "bottom", at: { x: 33, y: 177.57 } },
  "3": { side: "left", at: { x: 3, y: 72 } },
  "4": { side: "right", at: { x: 63, y: 72 } },
  "5": { side: "left", at: { x: 3, y: 108 } },
  "6": { side: "right", at: { x: 63, y: 108 } },
  "7": { side: "left", at: { x: 3, y: 144 } },
  "8": { side: "right", at: { x: 63, y: 144 } },
  "9": { side: "left", at: { x: 23, y: 18 } },
  "10": { side: "right", at: { x: 43, y: 18 } },
};

/** The round top of the valve, as half its width and its height in the path's box. */
const DOME = { a: 10, b: 9.75 };

export const Cylinder = ({
  className,
  dimensions = Border.DEFAULT_DIMENSIONS,
  borderRadius = Border.DEFAULT_RADIUS,
  strokeColor,
  fillColor,
  orientation = "left",
  scale,
}: RenderProps): ReactElement => {
  const held = Handle.useHeld(useNodeId());
  const radiusCSS = Border.cssRadius(border.constructRadius(borderRadius));
  const [sx, sy] = [dimensions.width / VIEW.width, dimensions.height / VIEW.height];
  const unit = (scale ?? 1) * Primitive.BASE_SCALE;
  const openings = Object.entries(PORTS).flatMap(([id, { side, at, dome }]) => {
    const tube = held.get(id)?.tube;
    if (tube == null) return [];
    const [a, b] = [DOME.a * sx, DOME.b * sy];
    const wall =
      dome === true
        ? (s: number): number => -b * (1 - Math.sqrt(Math.max(0, 1 - (s / a) ** 2)))
        : undefined;
    const frame = Nozzle.frame({ x: at.x * sx, y: at.y * sy }, side, wall);
    return [Nozzle.opening(frame, tube, STROKE_WIDTH, unit)];
  });
  const refreshDeps = `${dimensions.width} ${dimensions.height} ${radiusCSS}`;
  const bgColor = color.cssString(fillColor) ?? "none";
  const transform = `scale(${sx},${sy})`;

  return (
    <Primitive.Div
      orientation={orientation}
      className={CSS.cls(className, CSS.B("cylinder"))}
    >
      <Primitive.SVG
        dimensions={dimensions}
        orientation={orientation}
        scale={scale}
        strokeColor={strokeColor}
      >
        <path
          d="M23 33.6712C11.9844 36.0332 3 42.4382 3 52.8862V174.568C3 176.225 4.34315 177.568 6 177.568H60C61.6569 177.568 63 176.225 63 174.568V52.8862C63 36.3342 40.4511 29.9292 23 33.6712ZM23 33.6712V13.3181C23 0.318109 42.9975 0.318123 42.9975 13.3181V33.6712"
          vectorEffect="non-scaling-stroke"
          strokeWidth={STROKE_WIDTH}
          transform={transform}
          fill={bgColor}
        />
        <Nozzle.Openings
          openings={openings}
          fill={color.cssString(fillColor)}
          strokeWidth={STROKE_WIDTH}
        />
      </Primitive.SVG>
      <Handle.Boundary refreshDeps={refreshDeps} orientation={orientation}>
        <Handle.Handle
          location="top"
          orientation={orientation}
          left={50}
          top={2}
          id="1"
        />
        <Handle.Handle
          location="left"
          orientation={orientation}
          left={35}
          top={10}
          id="9"
        />
        <Handle.Handle
          location="right"
          orientation={orientation}
          left={65}
          top={10}
          id="10"
        />
        <Handle.Handle
          location="bottom"
          orientation={orientation}
          left={50}
          top={98.3333}
          id="2"
        />
        <Handle.Handle
          location="left"
          orientation={orientation}
          left={4}
          top={40}
          id="3"
        />
        <Handle.Handle
          location="right"
          orientation={orientation}
          left={96}
          top={40}
          id="4"
        />
        <Handle.Handle
          location="left"
          orientation={orientation}
          left={4}
          top={60}
          id="5"
        />
        <Handle.Handle
          location="right"
          orientation={orientation}
          left={96}
          top={60}
          id="6"
        />
        <Handle.Handle
          location="left"
          orientation={orientation}
          left={4}
          top={80}
          id="7"
        />
        <Handle.Handle
          location="right"
          orientation={orientation}
          left={96}
          top={80}
          id="8"
        />
      </Handle.Boundary>
    </Primitive.Div>
  );
};
