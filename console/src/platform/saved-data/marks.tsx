// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { CSSProperties, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Bar } from "@/platform/saved-data/data";
import { type Extent, extentOf, type Layout, yOf } from "@/platform/saved-data/layout";
import type { View } from "@/platform/saved-data/time";
import type { TimelineState } from "@/platform/saved-data/useTimeline";

const B = "saved-data-timeline";

const HANDLE_WIDTH = 6;
const HANDLE_HEIGHT = 28;
const MIN_HEIGHT = 2;

/** Sets the color of the marks in an element. */
export const colored = (color?: string): CSSProperties =>
  ({ "--console-saved-data-color": color }) as CSSProperties;

/** @returns the middle of the pixel at x, where a line of one pixel is sharp. */
export const crisp = (x: number): number => Math.round(x) + 0.5;

export interface BlockProps {
  layout: Layout;
  extent: Extent;
  className?: string;
  style?: CSSProperties;
}

/** Covers a stretch of the width over the full height of the bars. */
export const Block = ({
  layout: { top, bottom },
  extent: { left, right },
  ...rest
}: BlockProps): ReactElement => (
  <rect
    x={left}
    y={top}
    width={Math.max(0, right - left)}
    height={bottom - top}
    {...rest}
  />
);

export interface FillProps {
  layout: Layout;
  view: View;
  color: string;
  /** Whether another mark has the attention. */
  dimmed?: boolean;
}

/** Tints a stretch of time behind the bars. */
export const Fill = ({
  layout,
  view,
  color,
  dimmed = false,
}: FillProps): ReactElement => (
  <Block
    layout={layout}
    extent={extentOf(layout, view)}
    className={CSS.cls(CSS.BE(B, "fill"), dimmed && CSS.BEM(B, "fill", "dimmed"))}
    style={colored(color)}
  />
);

export interface OverProps {
  layout: Layout;
  view: View;
}

/** Lights up the time of the bar under the pointer. */
export const Over = ({ layout, view }: OverProps): ReactElement => (
  <Block
    layout={layout}
    extent={extentOf(layout, view)}
    className={CSS.BE(B, "over")}
  />
);

export interface BarsProps {
  timeline: Pick<TimelineState, "layout" | "bars" | "most">;
  color: string;
  /** @returns the sizes where the part of the bar to draw starts and ends. */
  partOf: (bar: Bar) => [from: number, to: number];
  dimmed?: boolean;
}

/** Draws one part of each bar in view, all in one color. */
export const Bars = ({
  timeline: { layout, bars, most },
  color,
  partOf,
  dimmed = false,
}: BarsProps): ReactElement => (
  <g
    className={CSS.cls(CSS.BE(B, "bars"), dimmed && CSS.BEM(B, "bars", "dimmed"))}
    style={colored(color)}
  >
    {bars.map((bar) => {
      const [from, to] = partOf(bar);
      if (to <= from) return null;
      const { left, right } = extentOf(layout, bar);
      const width = right - left;
      const low = yOf(layout, most, from);
      // A small part beside large ones still shows that there is data.
      const top = Math.min(yOf(layout, most, to), low - MIN_HEIGHT);
      return (
        <rect
          key={bar.start}
          x={left}
          y={top}
          width={Math.max(1, width - (width > 12 ? 2 : 1))}
          height={low - top}
        />
      );
    })}
  </g>
);

export interface HandleProps {
  layout: Layout;
  x: number;
  color: string;
  lit: boolean;
  /** Whether the user can drag the line, so it gets a grip. */
  draggable?: boolean;
}

/** A line over the bars at one time, with a grip to drag it by. */
export const Handle = ({
  layout: { top, bottom },
  x,
  color,
  lit,
  draggable = true,
}: HandleProps): ReactElement => (
  <g
    className={CSS.cls(CSS.BE(B, "handle"), lit && CSS.BEM(B, "handle", "lit"))}
    style={colored(color)}
  >
    <line x1={x} x2={x} y1={top} y2={bottom} />
    {draggable && (
      <rect
        x={x - HANDLE_WIDTH / 2}
        y={(top + bottom - HANDLE_HEIGHT) / 2}
        width={HANDLE_WIDTH}
        height={HANDLE_HEIGHT}
        rx={HANDLE_WIDTH / 2}
      />
    )}
  </g>
);

export interface SwatchProps extends PropsWithChildren {
  color?: string;
}

/** Text beside a square of the color that it names. */
export const Swatch = ({ color, children }: SwatchProps): ReactElement => (
  <span className={CSS.BE(B, "swatch")} style={colored(color)}>
    {children}
  </span>
);
