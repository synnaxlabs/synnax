// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/saved-data/Timeline.css";

import type { ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { axis } from "@synnaxlabs/pluto";
import { scale, Size } from "@synnaxlabs/x";
import type {
  MouseEvent,
  PointerEvent,
  PropsWithChildren,
  ReactElement,
  ReactNode,
} from "react";

import { CSS } from "@/platform/css";
import type { Bar } from "@/platform/saved-data/data";
import {
  type Chip,
  CHIP_WIDTH,
  isCovered,
  type Layout,
  type PlacedRange,
  type Point,
  sizeTicks,
  yOf,
} from "@/platform/saved-data/layout";
import { crisp, Over } from "@/platform/saved-data/marks";
import { RangeBar } from "@/platform/saved-data/RangeBar";
import { zoom } from "@/platform/saved-data/time";
import type { TimelineState } from "@/platform/saved-data/useTimeline";

const B = "saved-data-timeline";

const TICK = 5;
const CHIP_TOP = 4;
const ZOOM_IN = 0.4;
const ZOOM_OUT = 2.5;

const ticksOf = ({ view, left, right }: Layout): axis.Tick[] =>
  axis.newTickFactory({ type: "time" }).create({
    decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(view.start, view.end),
    size: right - left,
  });

/** Called with where on the timeline the pointer is. */
export type PointerHandler = (point: Point, e: PointerEvent<HTMLDivElement>) => void;

/** @returns where in the element that handles it an event is. */
export const pointIn = ({
  currentTarget,
  clientX,
  clientY,
}: MouseEvent<HTMLDivElement>): Point => {
  const { left, top } = currentTarget.getBoundingClientRect();
  return { x: clientX - left, y: clientY - top };
};

/** Props for {@link Timeline}. The children are the cards beside the pointer. */
export interface TimelineProps extends PropsWithChildren {
  timeline: TimelineState;
  /** What a press does: it starts a selection, picks a range, or moves a handle. */
  cursor?: "select" | "pick" | "resize";
  /** The bar to light up. */
  over?: Bar;
  /** The range under the pointer, here or in a list beside the timeline. */
  hovered?: ranger.Key;
  /** Returns the color of a range. Absent, each range has its own. */
  colorOf?: (range: PlacedRange) => string | undefined;
  isDimmed: (range: PlacedRange) => boolean;
  /** What to draw behind the bars, the bars, and what lies over them. */
  behind?: ReactNode;
  bars: ReactNode;
  handles?: ReactNode;
  chips: Chip[];
  legend?: ReactNode;
  hint?: ReactNode;
  /** Called with the range that the pointer goes on, or undefined when it leaves. */
  onHover: (key?: ranger.Key) => void;
  /** Called on each move. Return true during a drag, so that no range lights up. */
  onPointerMove?: (point: Point) => boolean;
  onPointerDown?: PointerHandler;
  onPointerUp?: PointerHandler;
  onPointerCancel?: () => void;
}

/**
 * Shows saved data over time: a bar of size for each step, with the ranges above. The
 * caller draws the bars and says what a press does.
 */
export const Timeline = ({
  timeline,
  cursor,
  over,
  hovered,
  colorOf,
  isDimmed,
  behind,
  bars,
  handles,
  chips,
  legend,
  hint,
  onHover,
  onPointerDown,
  onPointerMove,
  onPointerUp,
  onPointerCancel,
  children,
}: TimelineProps): ReactElement => {
  const { layout, size, drawn, most, resizeRef, surfaceRef } = timeline;
  const shown = layout.right > layout.left;
  return (
    <Flex.Box y empty full className={CSS.B(B)}>
      <div ref={resizeRef} className={CSS.BE(B, "frame")}>
        <div
          ref={surfaceRef}
          role="group"
          aria-label="Saved data over time"
          aria-busy={timeline.zooming}
          className={CSS.cls(
            CSS.BE(B, "surface"),
            cursor != null && CSS.BEM(B, "surface", cursor),
          )}
          onPointerDown={(e) => onPointerDown?.(pointIn(e), e)}
          onPointerMove={(e) => {
            const point = pointIn(e);
            timeline.setPointer(point);
            if (onPointerMove?.(point) === true) return;
            const key = timeline.rangeAt(point)?.key;
            if (key !== hovered) onHover(key);
          }}
          onPointerUp={(e) => onPointerUp?.(pointIn(e), e)}
          onPointerCancel={onPointerCancel}
          onPointerLeave={() => {
            timeline.setPointer(undefined);
            if (hovered != null) onHover(undefined);
          }}
        >
          {shown && (
            <>
              <svg width={size.width} height={size.height}>
                <Axes timeline={{ layout, most }} chips={chips}>
                  {behind}
                  {over != null && <Over layout={layout} view={over} />}
                  {bars}
                </Axes>
                {handles}
              </svg>
              {drawn.map((bar) => (
                <RangeBar
                  key={bar.range.key}
                  layout={layout}
                  bar={bar}
                  color={colorOf == null ? bar.range.color : colorOf(bar.range)}
                  hovered={bar.range.key === hovered}
                  dimmed={isDimmed(bar.range)}
                />
              ))}
              {chips.map(({ key, left, text, raised = false }) => (
                <span
                  key={key}
                  className={CSS.cls(
                    CSS.BE(B, "chip"),
                    raised && CSS.BEM(B, "chip", "raised"),
                  )}
                  style={{ left, top: layout.bottom + CHIP_TOP, width: CHIP_WIDTH }}
                >
                  {text}
                </span>
              ))}
            </>
          )}
          {children}
        </div>
      </div>
      <Flex.Box x align="center" justify="between" className={CSS.BE(B, "foot")}>
        <Flex.Box x align="center" gap="large" className={CSS.BE(B, "legend")}>
          <Caption timeline={timeline}>{legend}</Caption>
        </Flex.Box>
        <Flex.Box x align="center" gap="large">
          {hint != null && (
            <Text.Text level="small" color={9} className={CSS.BE(B, "hint")}>
              {hint}
            </Text.Text>
          )}
          <ZoomButtons timeline={timeline} />
        </Flex.Box>
      </Flex.Box>
    </Flex.Box>
  );
};

export interface CaptionProps extends PropsWithChildren {
  timeline: Pick<TimelineState, "step" | "error" | "retry">;
}

/** Says what the bars show, or that they did not load. */
export const Caption = ({
  timeline: { step, error, retry },
  children,
}: CaptionProps): ReactElement => {
  if (error != null)
    return (
      <>
        <Text.Text level="small" status="error">
          Failed to read the saved data
        </Text.Text>
        <Button.Button size="small" variant="text" onClick={retry}>
          Try again
        </Button.Button>
      </>
    );
  return (
    <>
      <Text.Text level="small" color={9}>
        Saved data{step != null && ` per ${step.name}`}
      </Text.Text>
      {children}
    </>
  );
};

const NO_CHIPS: Chip[] = [];

export interface AxesProps extends PropsWithChildren {
  timeline: Pick<TimelineState, "layout" | "most">;
  /** They cover the labels under them. */
  chips?: Chip[];
}

/** Draws the grid behind the children, and the axes over them. */
export const Axes = ({
  timeline: { layout, most },
  chips = NO_CHIPS,
  children,
}: AxesProps): ReactElement => {
  const { left, right, top, bottom } = layout;
  const ticks = ticksOf(layout);
  return (
    <>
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
        const at = yOf(layout, most, size);
        const y = crisp(at);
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
              y={at}
            >
              {size === 0 ? "0" : new Size(size).toString("semantic")}
            </text>
          </g>
        );
      })}
      {children}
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
    </>
  );
};

interface ZoomButtonsProps {
  timeline: TimelineState;
}

const ZoomButtons = ({
  timeline: {
    layout: { view },
    all,
    zoomed,
    zoomTo,
  },
}: ZoomButtonsProps): ReactElement => {
  const middle = (view.start + view.end) / 2;
  return (
    <Flex.Box x gap="tiny">
      <Button.Button
        size="small"
        variant="text"
        tooltip="Zoom out"
        disabled={!zoomed}
        onClick={() => zoomTo(zoom(view, all, ZOOM_OUT, middle))}
      >
        <Icon.Subtract />
      </Button.Button>
      <Button.Button
        size="small"
        variant="text"
        tooltip="Zoom in"
        onClick={() => zoomTo(zoom(view, all, ZOOM_IN, middle))}
      >
        <Icon.Add />
      </Button.Button>
      <Button.Button
        size="small"
        variant="text"
        tooltip="Reset zoom"
        disabled={!zoomed}
        onClick={() => zoomTo(all)}
      >
        <Icon.Expand />
      </Button.Button>
    </Flex.Box>
  );
};
