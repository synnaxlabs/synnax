// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useCombinedRefs } from "@synnaxlabs/lyra/hooks";
import { type CrudeTimeSpan, dimensions, direction, location } from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import { usePartClicks } from "@/schematic/node/common/custom/clicks";
import { moves, type Reading } from "@/schematic/node/common/custom/motion";
import { useMotionContext } from "@/schematic/node/common/custom/MotionProvider";
import type { Paint } from "@/schematic/node/common/custom/paint";
import { useRender } from "@/schematic/node/common/custom/render";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Region } from "@/schematic/node/common/region";

/**
 * DRAWING_CLASS is the class of the root of a symbol drawing. A shape in it fills only
 * when it sets a fill.
 */
export const DRAWING_CLASS = CSS.BE("symbol", "drawing");

export interface DrawingProps extends Primitive.SVGBasedProps {
  spec: schematic.symbol.Spec;
  /**
   * Marks a drawing that ships with Pluto. Its markup mounts without the sanitizer, and
   * shapes with no stroke of their own take the symbol color.
   */
  builtin?: boolean;
  /** paints are the paints of the spec's looks, from usePaints. */
  paints?: Paint[];
  /**
   * readings holds the reading of each state of the spec by key. Copy it on change.
   * A state with no reading reads as a state with no source.
   */
  readings?: Record<string, Reading>;
  /**
   * motionDisabled stops spin, flow, and blink, and makes level, rotate, and move jump
   * to each new fraction.
   */
  motionDisabled?: boolean;
  /** partClicks holds what a click on each part does, by part key. */
  partClicks?: Record<string, () => void>;
  /** onClickDelay is how long a press on a part lasts before its click runs. */
  onClickDelay?: CrudeTimeSpan;
  /**
   * mirrored draws the symbol and its handles flipped across its vertical axis, before
   * its orientation turns it. Text in the drawing stays readable.
   */
  mirrored?: boolean;
  /**
   * frame is the size, in the units of the drawing, of the box the symbol keeps. A
   * drawing of another size centers on it, so the points where pipes meet the symbol
   * stay where they were. Absent, the box is the drawing's.
   */
  frame?: dimensions.Dimensions;
}

// The size of a drawing's frame, in pixels.
const FRAME_WIDTH = CSS.variable("custom-drawing-frame-width");
const FRAME_HEIGHT = CSS.variable("custom-drawing-frame-height");

const NO_READINGS: Record<string, Reading> = {};
const NO_CLICKS: Record<string, () => void> = {};

/**
 * Draws a custom symbol and its handles from a spec, inside a Primitive.Div or a
 * Toggle.Button. It draws nothing when the markup does not parse. A spec whose looks
 * move needs a MotionProvider above the drawing.
 */
export const Drawing = ({
  spec,
  paints,
  builtin = false,
  orientation = "left",
  scale = 1,
  strokeColor,
  readings = NO_READINGS,
  motionDisabled = false,
  partClicks = NO_CLICKS,
  onClickDelay,
  mirrored = false,
  frame,
}: DrawingProps): ReactElement | null => {
  const context = useMotionContext();
  if (context == null && spec.looks.some(moves))
    throw new Error("Custom.Drawing draws motion only inside a Custom.MotionProvider");
  const motion =
    context == null ? undefined : { ...context, readings, disabled: motionDisabled };
  const setDrawing = useRender({
    spec,
    paints,
    strokeColor,
    builtin,
    motion,
    mirrored,
  });
  const { ref, ...parts } = usePartClicks({
    spec,
    clicks: partClicks,
    delay: onClickDelay,
  });
  const groupRef = useRef<SVGGElement>(null);
  const hostRef = useCombinedRefs(setDrawing, ref, groupRef);
  // A drawing sized to its pipe can spill over its node, and lines keep clear of it.
  Keepout.useRemeasure(groupRef, frame == null ? null : spec);
  const dims = Region.measure(spec.drawing.markup);
  if (dims == null) return null;
  // Primitive.SVG shrinks built-in drawings by BASE_SCALE. A spec sets its own scale.
  const svgScale =
    (Primitive.resolveScale(spec.scale) * Primitive.resolveScale(scale)) /
    Primitive.BASE_SCALE;
  const box = frame ?? dims;
  const framed = !dimensions.equals(box, dims);
  // A handle sits at the same point of the drawing, measured from the frame.
  const place = ({ x, y }: { x: number; y: number }) => ({
    x: (x * dims.width - (dims.width - box.width) / 2) / box.width,
    y: (y * dims.height - (dims.height - box.height) / 2) / box.height,
  });
  const svg = (
    <Primitive.SVG
      dimensions={dims}
      orientation={orientation}
      scale={svgScale}
      strokeColor={strokeColor}
      className={CSS.cls(DRAWING_CLASS, !builtin && CSS.B("custom-drawing"))}
    >
      <g transform={mirrored ? `translate(${dims.width} 0) scale(-1 1)` : undefined}>
        <g ref={hostRef} {...parts} />
      </g>
    </Primitive.SVG>
  );
  const px = dimensions.scale(
    direction.construct(orientation) === "y" ? dimensions.swap(box) : box,
    svgScale * Primitive.BASE_SCALE,
  );
  return (
    <>
      {framed ? (
        <div
          className={CSS.BE("custom-drawing", "frame")}
          style={{ [FRAME_WIDTH]: `${px.width}px`, [FRAME_HEIGHT]: `${px.height}px` }}
        >
          {svg}
        </div>
      ) : (
        svg
      )}
      <Handle.Boundary orientation={orientation}>
        {spec.handles.map((handle) => (
          <Handle.Handle
            key={handle.key}
            id={handle.key}
            location={
              mirrored && direction.construct(handle.orientation) === "x"
                ? location.swap(handle.orientation)
                : handle.orientation
            }
            orientation={orientation}
            left={
              (mirrored ? 1 - place(handle.position).x : place(handle.position).x) * 100
            }
            top={place(handle.position).y * 100}
          />
        ))}
      </Handle.Boundary>
    </>
  );
};
