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
import { Flow } from "@/schematic/flow";
import { Border } from "@/schematic/node/common/border";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Nozzle } from "@/schematic/node/vessels/nozzle";
import { Tube } from "@/schematic/tube";

const { WALL } = Tube;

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

/** BODY is the outline of the cylinder below its valve, in the units of the box. */
const BODY =
  "M3 52.8862V174.568C3 176.225 4.34315 177.568 6 177.568H60C61.6569 177.568 63 176.225 63 174.568V52.8862C63 36.3342 40.4511 29.9292 23 33.6712C11.9844 36.0332 3 42.4382 3 52.8862Z";

/** MEDIUM tints a cylinder with no fill color in its medium, in the wall's color. */
const MEDIUM = `color-mix(in srgb, var(--pluto-symbol-display) ${Flow.TINT.rest * 100}%, transparent)`;

/** Port is a handle where a pipe joins the cylinder, in the units of the path's box. */
interface Port {
  side: location.Outer;
  at: xy.XY;
  /**
   * valve is true for a port on the valve. It never opens, because the valve is
   * narrower than the curves that would join a pipe to it.
   */
  valve?: boolean;
}

/**
 * STRAIGHT is where the wall of each side that a pipe can open runs straight, along the
 * side, in the units of the path's box: each long side from the end of the head to its
 * bottom corner, and the bottom between its corners.
 */
const STRAIGHT: Partial<Record<location.Outer, [number, number]>> = {
  left: [52.8862, 174.568],
  right: [52.8862, 174.568],
  bottom: [6, 60],
};

const PORTS: Record<string, Port> = {
  "1": { side: "top", at: { x: 33, y: 3.57 }, valve: true },
  "2": { side: "bottom", at: { x: 33, y: 177.57 } },
  "3": { side: "left", at: { x: 3, y: 72 } },
  "4": { side: "right", at: { x: 63, y: 72 } },
  "5": { side: "left", at: { x: 3, y: 108 } },
  "6": { side: "right", at: { x: 63, y: 108 } },
  "7": { side: "left", at: { x: 3, y: 144 } },
  "8": { side: "right", at: { x: 63, y: 144 } },
  "9": { side: "left", at: { x: 23, y: 18 }, valve: true },
  "10": { side: "right", at: { x: 43, y: 18 }, valve: true },
};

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
  const openings = Object.entries(PORTS).flatMap(([id, { side, at, valve }]) => {
    const tube = held.get(id)?.tube;
    if (tube == null || valve === true) return [];
    const straight = STRAIGHT[side];
    if (straight == null)
      throw new Error(`cylinder port ${id} opens a side with no wall`);
    // A fillet ends where its side stops running straight.
    const [along, k] = side === "bottom" ? [at.x, sx] : [at.y, sy];
    const reach: [number, number] = [
      (along - straight[0]) * k,
      (straight[1] - along) * k,
    ];
    const frame = Nozzle.frame({ x: at.x * sx, y: at.y * sy }, side, undefined, reach);
    return [Nozzle.opening(frame, tube, WALL, unit)];
  });
  const refreshDeps = `${dimensions.width} ${dimensions.height} ${radiusCSS}`;
  const bgColor = color.cssString(fillColor) ?? "none";
  const tinted = fillColor == null;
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
        {tinted && (
          <>
            <path
              d={BODY}
              transform={transform}
              fill="var(--pluto-gray-l0)"
              stroke="none"
            />
            <path d={BODY} transform={transform} fill={MEDIUM} stroke="none" />
          </>
        )}
        <path
          className={CSS.BE("cylinder", "wall")}
          d="M23 33.6712C11.9844 36.0332 3 42.4382 3 52.8862V174.568C3 176.225 4.34315 177.568 6 177.568H60C61.6569 177.568 63 176.225 63 174.568V52.8862C63 36.3342 40.4511 29.9292 23 33.6712ZM23 33.6712V13.3181C23 0.318109 42.9975 0.318123 42.9975 13.3181V33.6712"
          vectorEffect="non-scaling-stroke"
          strokeWidth={WALL}
          transform={transform}
          fill={bgColor}
        />
        <Nozzle.Openings
          openings={openings}
          fill={tinted ? MEDIUM : color.cssString(fillColor)}
          strokeWidth={WALL}
        />
      </Primitive.SVG>
      <Handle.Boundary refreshDeps={refreshDeps} orientation={orientation}>
        {Object.entries(PORTS).map(([id, { side, at }]) => (
          <Handle.Handle
            key={id}
            location={side}
            orientation={orientation}
            left={(at.x / VIEW.width) * 100}
            top={(at.y / VIEW.height) * 100}
            id={id}
          />
        ))}
      </Handle.Boundary>
    </Primitive.Div>
  );
};
