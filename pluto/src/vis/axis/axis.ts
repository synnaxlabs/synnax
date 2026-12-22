// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type box,
  color,
  type dimensions,
  type direction,
  location,
  type xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import {
  type Tick,
  tickFactoryProps,
  type TickFactoryRenderParams,
  tickType,
} from "@/vis/axis/ticks";

/** The width in pixels of the mark that a break draws over its seam. */
export const BREAK_WIDTH = 12;
/** The height in pixels of the mark that a break draws across the axis line. */
export const BREAK_HEIGHT = 12;

/**
 * The least spacing in pixels between the ticks of an axis in each direction. An axis
 * draws a smaller spacing as this one. Round values can put ticks closer than their
 * spacing, down to about two thirds of it, and a label must still fit there: a clock
 * time such as "11:40" on x, and a line of digits on y.
 */
export const MIN_TICK_SPACING: Record<direction.Direction, number> = { x: 50, y: 15 };

export const axisStateZ = tickFactoryProps.extend({
  color: color.colorZ,
  type: tickType.default("linear"),
  font: z.string(),
  showGrid: z.boolean().default(true),
  location: location.outerZ,
  gridColor: color.colorZ,
});

export type AxisState = z.input<typeof axisStateZ>;
export type ParsedAxisState = z.infer<typeof axisStateZ>;

export interface AxisProps extends Omit<TickFactoryRenderParams, "size"> {
  plot: box.Box;
  /** The region that holds the plot and its axes. No label draws past it. */
  container: box.Box;
  position: xy.XY;
  size: number;
  /** The decimal positions across the axis of open breaks, which draw a faint mark. */
  openBreaks?: number[];
}

/** A tick with the size of the label that it draws. */
export interface MeasuredTick extends Tick {
  dimensions: dimensions.Dimensions;
}

/** What an axis draws in a frame. */
export interface Layout {
  props: AxisProps;
  /** The ticks, each with its label measured once. */
  ticks: MeasuredTick[];
  /** The position in pixels of each seam between two segments that the axis shows. */
  seams: number[];
  /** The size in pixels that the ticks and their labels take across the axis. */
  size: number;
}

export interface Axis {
  setState: (state: AxisState) => void;
  /** @returns the ticks of the axis and their sizes. It draws nothing. */
  layout: (props: AxisProps) => Layout;
  draw: (layout: Layout) => void;
}
