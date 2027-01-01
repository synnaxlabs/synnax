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
import {
  type color,
  type CrudeTimeSpan,
  dimensions,
  direction,
  location,
  type xy,
} from "@synnaxlabs/x";
import { type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Keepout } from "@/schematic/keepout";
import {
  type Cycle,
  type Outline,
  paddingOf,
} from "@/schematic/node/common/custom/builtin";
import { usePartClicks } from "@/schematic/node/common/custom/clicks";
import { moves } from "@/schematic/node/common/custom/motion";
import { useMotionContext } from "@/schematic/node/common/custom/MotionProvider";
import type { Paint } from "@/schematic/node/common/custom/paint";
import { useRender } from "@/schematic/node/common/custom/render";
import { NO_READINGS, type Readings } from "@/schematic/node/common/custom/state";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { Region } from "@/schematic/node/common/region";
import { Command } from "@/vis/command";

/**
 * DRAWING_CLASS is the class of the root of a symbol drawing. A shape in it fills only
 * when it sets a fill.
 */
export const DRAWING_CLASS = CSS.BE("symbol", "drawing");
const MOVING_CLASS = CSS.BEM("symbol", "drawing", "moving");

/** Light is a light that goes round the outline of a symbol. */
export interface Light {
  outline: Outline;
  /** The color of the symbol. */
  color?: color.Crude;
}

export interface DrawingProps extends Primitive.OrientableProps {
  spec: schematic.symbol.Spec;
  scale?: number;
  /**
   * Marks a drawing that ships with Pluto. Its markup mounts without the sanitizer, and
   * shapes with no stroke of their own take the symbol color.
   */
  builtin?: boolean;
  /** paints are the paints of the spec's looks, from usePaints. */
  paints?: Paint[];
  /** readings are what the states of the spec read. Copy them on change. */
  readings?: Readings;
  /**
   * motionDisabled stops spin, flow, and blink, and makes level, rotate, and move jump
   * to each new fraction.
   */
  motionDisabled?: boolean;
  /**
   * still draws the drawing as drawn and moves none of its parts, as a thumbnail does.
   * A still drawing needs no MotionProvider.
   */
  still?: boolean;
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
   * frame is the box the symbol keeps when its drawing changes size, so the points
   * where pipes meet the symbol stay where they were. Absent, the box is the drawing's.
   */
  frame?: Frame;
  /** cycle moves the working parts of a built-in pump. */
  cycle?: Cycle;
  /** light goes round the symbol while its device can still respond to a command. */
  light?: Light;
}

/** Frame is the box a symbol keeps, in the units of its drawing. */
export interface Frame {
  dimensions: dimensions.Dimensions;
  /**
   * anchor is where the drawing attaches to the frame, as a share of the frame.
   * Absent, the drawing centers on the frame.
   */
  anchor?: xy.XY;
  /** The handle that stays at the anchor while the drawing changes size. */
  mount?: string;
}

const CENTER: xy.XY = { x: 0.5, y: 0.5 };

// The size of a drawing's frame, and where the drawing sits in it, in pixels.
const FRAME_WIDTH = CSS.variable("custom-drawing-frame-width");
const FRAME_HEIGHT = CSS.variable("custom-drawing-frame-height");
const FRAME_X = CSS.variable("custom-drawing-frame-x");
const FRAME_Y = CSS.variable("custom-drawing-frame-y");

/** Placement is where a drawing sits in its frame, in pixels, as a symbol shows it. */
export interface Placement {
  frame: dimensions.Dimensions;
  /** padded passes presses outside the body through to the canvas while editing. */
  padded?: boolean;
  /** effects keeps the labels clear of a drawing's light, field or sound. */
  effects?: boolean;
  /** inset is how far the drawing sits inside the frame on each side. */
  inset: Record<location.Outer, number>;
}

export interface PlaceInFrameParams extends Pick<
  DrawingProps,
  "spec" | "frame" | "scale" | "orientation" | "mirrored"
> {}

const drawingAnchor = (
  frame: Frame | undefined,
  spec: schematic.symbol.Spec,
): xy.XY => {
  if (frame?.mount == null) return frame?.anchor ?? CENTER;
  const handle = spec.handles.find((h) => h.key === frame.mount);
  if (handle == null) throw new Error(`No symbol handle named ${frame.mount}`);
  return handle.position;
};

const place = (
  dims: dimensions.Dimensions,
  spec: schematic.symbol.Spec,
  {
    frame,
    scale = 1,
    orientation = "left",
    mirrored = false,
  }: Omit<PlaceInFrameParams, "spec">,
): Placement | null => {
  if (
    frame == null ||
    (frame.mount == null && dimensions.equals(frame.dimensions, dims))
  )
    return null;
  // Primitive.SVG shows a drawing at its spec's scale times the node's.
  const px = Primitive.resolveScale(spec.scale) * Primitive.resolveScale(scale);
  const turned = direction.construct(orientation) === "y";
  const toPx = (d: dimensions.Dimensions): dimensions.Dimensions =>
    dimensions.scale(turned ? dimensions.swap(d) : d, px);
  const [box, drawn] = [toPx(frame.dimensions), toPx(dims)];
  const turn = (point: xy.XY) =>
    Handle.adjust(point.y * 100, (mirrored ? 1 - point.x : point.x) * 100, orientation);
  const at = turn(frame.anchor ?? CENTER);
  const source = frame.mount == null ? at : turn(drawingAnchor(frame, spec));
  const left = (at.left / 100) * box.width - (source.left / 100) * drawn.width;
  const top = (at.top / 100) * box.height - (source.top / 100) * drawn.height;
  return {
    frame: box,
    inset: {
      left,
      top,
      right: box.width - drawn.width - left,
      bottom: box.height - drawn.height - top,
    },
  };
};

/**
 * placeInFrame returns where the drawing of spec sits in its frame, as a symbol at
 * scale, orientation, and mirrored shows it. It returns null when the drawing fills its
 * box or its markup does not parse.
 */
export const placeInFrame = ({
  spec,
  ...rest
}: PlaceInFrameParams): Placement | null => {
  if (rest.frame == null) return null;
  const dims = Region.measure(spec.drawing.markup);
  return dims == null ? null : place(dims, spec, rest);
};

/** bodyInFrame places edit controls around the body, excluding the space a symbol
 * keeps in its drawing to center its pipe. */
export const bodyInFrame = ({
  spec,
  frame,
  scale,
  orientation = "left",
  mirrored,
}: PlaceInFrameParams): Placement | null => {
  const padding = paddingOf(spec);
  if (padding == null)
    return placeInFrame({ spec, frame, scale, orientation, mirrored });
  const dims = Region.measure(spec.drawing.markup);
  if (dims == null) return null;
  const placed = place(dims, spec, { frame, scale, orientation, mirrored });
  const px = Primitive.resolveScale(spec.scale) * Primitive.resolveScale(scale);
  const inset = placed?.inset ?? { top: 0, right: 0, bottom: 0, left: 0 };
  for (const side of location.OUTER_LOCATIONS) {
    const edge =
      mirrored && direction.construct(side) === "x" ? location.swap(side) : side;
    inset[Handle.smart(edge, orientation)] += padding[side] * px;
  }
  const turned = direction.construct(orientation) === "y";
  return {
    frame: placed?.frame ?? dimensions.scale(turned ? dimensions.swap(dims) : dims, px),
    padded: padding.keepFrame !== true,
    effects: padding.effects,
    inset,
  };
};

const NO_CLICKS: Record<string, () => void> = {};

// A reading copies the spec. Memoize the measurement by markup alone.
const useDimensions = (markup: string) => Region.measure(markup);

/**
 * Draws a custom symbol and its handles from a spec, inside a Primitive.Div or a
 * Toggle.Button. It draws nothing when the markup does not parse. A spec whose looks
 * move needs a MotionProvider above the drawing, unless it draws still.
 */
export const Drawing = ({
  spec,
  paints,
  builtin = false,
  orientation = "left",
  scale = 1,
  readings = NO_READINGS,
  motionDisabled = false,
  still = false,
  partClicks = NO_CLICKS,
  onClickDelay,
  mirrored = false,
  frame,
  cycle,
  light,
}: DrawingProps): ReactElement | null => {
  const context = useMotionContext();
  const moving = !still && (spec.looks.some(moves) || cycle != null);
  if (context == null && moving)
    throw new Error("Custom.Drawing draws motion only inside a Custom.MotionProvider");
  const motion =
    context == null || still
      ? undefined
      : { ...context, readings, disabled: motionDisabled, cycle };
  const setDrawing = useRender({
    spec,
    paints,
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
  const dims = useDimensions(spec.drawing.markup);
  if (dims == null) return null;
  const placed = place(dims, spec, { frame, scale, orientation, mirrored });
  // Primitive.SVG shrinks built-in drawings by BASE_SCALE. A spec sets its own scale.
  const px = Primitive.resolveScale(spec.scale) * Primitive.resolveScale(scale);
  const svgScale = px / Primitive.BASE_SCALE;
  const box = frame?.dimensions ?? dims;
  const anchor = frame?.anchor ?? CENTER;
  const source = drawingAnchor(frame, spec);
  // Measure each handle from the point where the drawing attaches to its frame.
  const placeHandle = ({ x, y }: xy.XY): xy.XY => ({
    x: (x * dims.width + (anchor.x * box.width - source.x * dims.width)) / box.width,
    y:
      (y * dims.height + (anchor.y * box.height - source.y * dims.height)) / box.height,
  });
  // Ports can move inside a fixed frame without triggering a resize.
  const handles = spec.handles.map(({ key, orientation: side, position }) => {
    const { x, y } = placeHandle(position);
    return {
      id: key,
      location:
        mirrored && direction.construct(side) === "x" ? location.swap(side) : side,
      left: (mirrored ? 1 - x : x) * 100,
      top: y * 100,
    };
  });
  const refreshDeps =
    frame == null
      ? undefined
      : handles.map(({ id, left, top }) => `${id}:${left},${top}`).join(" ");
  const svg = (
    <Primitive.SVG
      dimensions={dims}
      orientation={orientation}
      scale={svgScale}
      className={CSS.cls(
        DRAWING_CLASS,
        moving && MOVING_CLASS,
        !builtin && CSS.B("custom-drawing"),
      )}
    >
      <g transform={mirrored ? `translate(${dims.width} 0) scale(-1 1)` : undefined}>
        <g ref={hostRef} {...parts} />
        {light != null && (
          <g transform={`translate(${light.outline.at.x} ${light.outline.at.y})`}>
            <Command.PathLight
              path={light.outline.path}
              scale={px}
              color={light.color}
            />
          </g>
        )}
      </g>
    </Primitive.SVG>
  );
  return (
    <>
      {placed != null ? (
        <div
          className={CSS.BE("custom-drawing", "frame")}
          style={{
            [FRAME_WIDTH]: `${placed.frame.width}px`,
            [FRAME_HEIGHT]: `${placed.frame.height}px`,
            [FRAME_X]: `${placed.inset.left}px`,
            [FRAME_Y]: `${placed.inset.top}px`,
          }}
        >
          {svg}
        </div>
      ) : (
        svg
      )}
      <Handle.Boundary orientation={orientation} refreshDeps={refreshDeps}>
        {handles.map((handle) => (
          <Handle.Handle key={handle.id} {...handle} orientation={orientation} />
        ))}
      </Handle.Boundary>
    </>
  );
};
