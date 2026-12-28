// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { axis } from "@synnaxlabs/pluto";
import { Size } from "@synnaxlabs/x";
import { type CSSProperties, type ReactElement, useId } from "react";

import { CSS } from "@/platform/css";
import type { Bar } from "@/platform/framer/deletion/data";
import {
  type Chip,
  type DrawnBar,
  type Edge,
  type Extent,
  extentOf,
  isCovered,
  type Layout,
  sizeTicks,
  xOf,
} from "@/platform/framer/deletion/layout";
import type { View } from "@/platform/framer/deletion/time";

const B = "delete-timeline";

const TICK = 5;
const HEADROOM = 1.12;
const MAX_LINES = 60;
const HANDLE_WIDTH = 6;
const HANDLE_HEIGHT = 28;

// A line of one pixel is sharp only at the middle of a pixel.
const crisp = (x: number): number => Math.round(x) + 0.5;

const colorVar = (color?: string): CSSProperties | undefined =>
  color == null ? undefined : ({ "--console-range-color": color } as CSSProperties);

interface BarsProps {
  layout: Layout;
  bars: Bar[];
  yOf: (size: number) => number;
  /** Leaves out the part of each bar that is in ranges. */
  outsideRanges?: boolean;
  className: string;
}

const Bars = ({
  layout,
  bars,
  yOf,
  outsideRanges = false,
  className,
}: BarsProps): ReactElement[] =>
  bars.flatMap((bar) => {
    const from = outsideRanges ? bar.inRanges : 0;
    if (bar.size <= from) return [];
    const { left, right } = extentOf(layout, bar);
    const width = right - left;
    // A small bar beside large ones still shows that there is data.
    const top = Math.min(yOf(bar.size), yOf(from) - (from === 0 ? 2 : 0));
    return [
      <rect
        key={bar.start}
        className={className}
        x={left}
        y={top}
        width={Math.max(1, width - (width > 12 ? 2 : 1))}
        height={yOf(from) - top}
      />,
    ];
  });

interface FillProps {
  layout: Layout;
  extent: Extent;
  className: string;
}

/** Fills a stretch of time over the full height of the plot. */
const Fill = ({ layout, extent, className }: FillProps): ReactElement => (
  <rect
    className={className}
    x={extent.left}
    y={layout.top}
    width={Math.max(0, extent.right - extent.left)}
    height={layout.bottom - layout.top}
  />
);

export interface PlotProps {
  layout: Layout;
  height: number;
  bars: Bar[];
  ranges: DrawnBar[];
  hovered?: string;
  /** The bar under the pointer. */
  over?: Bar;
  /** The stretches of time that the delete takes. */
  taken: View[];
  /** Whether the delete has a start or an end, so its time gets a fill. */
  bounded: boolean;
  keepRanges: boolean;
  handles: Partial<Record<Edge, number>>;
  lit?: Edge;
  chips: Chip[];
  ticks: axis.Tick[];
}

const EDGES: Edge[] = ["start", "end"];

/** Draws the bars with their axes, the ranges behind them, and what a delete takes. */
export const Plot = ({
  layout,
  height,
  bars,
  ranges,
  hovered,
  over,
  taken,
  bounded,
  keepRanges,
  handles,
  lit,
  chips,
  ticks,
}: PlotProps): ReactElement => {
  const clip = useId();
  const { left, right, top, bottom, view, width } = layout;
  const most = bars.reduce((m, { size }) => Math.max(m, size), 0) * HEADROOM;
  const yOf = (size: number): number =>
    bottom - (most === 0 ? 0 : (size / most) * (bottom - top));
  // More lines than this read as noise, and the strip still shows each range.
  const lined = ranges.length <= MAX_LINES ? ranges : [];
  const isHovered = ({ range }: DrawnBar): boolean => range.key === hovered;
  return (
    <svg width={width} height={height}>
      <defs>
        <clipPath id={clip}>
          {taken.map((t) => {
            const extent = extentOf(layout, t);
            return (
              <rect
                key={t.start}
                x={extent.left}
                width={Math.max(0, extent.right - extent.left)}
                height={bottom}
              />
            );
          })}
        </clipPath>
      </defs>
      {ticks.map(({ position }) => (
        <line
          key={position}
          className={CSS.BE(B, "grid")}
          x1={crisp(left + position)}
          x2={crisp(left + position)}
          y1={top}
          y2={bottom}
        />
      ))}
      {sizeTicks(most).map((size) => {
        const y = crisp(yOf(size));
        return (
          <g key={size}>
            {size > 0 && (
              <line className={CSS.BE(B, "grid")} x1={left} x2={right} y1={y} y2={y} />
            )}
            <line
              className={CSS.BE(B, "axis")}
              x1={left - TICK}
              x2={left}
              y1={y}
              y2={y}
            />
            <text
              className={CSS.cls(CSS.BE(B, "label"), CSS.BEM(B, "label", "size"))}
              x={left - TICK - 6}
              y={yOf(size)}
            >
              {size === 0 ? "0" : new Size(size).toString("semantic")}
            </text>
          </g>
        );
      })}
      {lined.map(
        (bar) =>
          (!bar.range.enclosing || isHovered(bar)) && (
            <g key={bar.range.key} style={colorVar(bar.range.color)}>
              <Fill
                layout={layout}
                extent={bar.extent}
                className={CSS.cls(
                  CSS.BE(B, "band"),
                  isHovered(bar) && CSS.BEM(B, "band", "hovered"),
                )}
              />
            </g>
          ),
      )}
      {bounded &&
        taken.map((t) => (
          <Fill
            key={t.start}
            layout={layout}
            extent={extentOf(layout, t)}
            className={CSS.BE(B, "taken")}
          />
        ))}
      {over != null && (
        <Fill
          layout={layout}
          extent={extentOf(layout, over)}
          className={CSS.BE(B, "over")}
        />
      )}
      {lined.map((bar) => {
        const { start, end, key, color } = bar.range;
        const times = [start, end].filter((t) => t >= view.start && t <= view.end);
        return (
          <g
            key={key}
            className={CSS.cls(
              CSS.BE(B, "bounds"),
              isHovered(bar) && CSS.BEM(B, "bounds", "hovered"),
            )}
            style={colorVar(color)}
          >
            {times.map((time) => {
              const x = crisp(xOf(layout, time));
              return <line key={time} x1={x} x2={x} y1={top} y2={bottom} />;
            })}
          </g>
        );
      })}
      <Bars layout={layout} bars={bars} yOf={yOf} className={CSS.BE(B, "bar")} />
      <g clipPath={`url(#${clip})`}>
        <Bars
          layout={layout}
          bars={bars}
          yOf={yOf}
          outsideRanges={keepRanges}
          className={CSS.cls(CSS.BE(B, "bar"), CSS.BEM(B, "bar", "goes"))}
        />
      </g>
      <path
        className={CSS.BE(B, "axis")}
        d={`M ${left - 0.5} ${top} V ${bottom + 0.5} H ${right}`}
      />
      {ticks.map(({ position, label }) => {
        const x = left + position;
        return (
          <g key={position}>
            <line
              className={CSS.BE(B, "axis")}
              x1={crisp(x)}
              x2={crisp(x)}
              y1={bottom}
              y2={bottom + TICK}
            />
            {!isCovered(chips, x) && x > left + 12 && x < right - 12 && (
              <text className={CSS.BE(B, "label")} x={x} y={bottom + TICK + 13}>
                {label}
              </text>
            )}
          </g>
        );
      })}
      {EDGES.map((edge) => {
        const x = handles[edge];
        if (x == null) return null;
        return (
          <g
            key={edge}
            className={CSS.cls(
              CSS.BE(B, "handle"),
              lit === edge && CSS.BEM(B, "handle", "lit"),
            )}
          >
            <line x1={x} x2={x} y1={top} y2={bottom} />
            <rect
              x={x - HANDLE_WIDTH / 2}
              y={(top + bottom - HANDLE_HEIGHT) / 2}
              width={HANDLE_WIDTH}
              height={HANDLE_HEIGHT}
              rx={HANDLE_WIDTH / 2}
            />
          </g>
        );
      })}
    </svg>
  );
};
