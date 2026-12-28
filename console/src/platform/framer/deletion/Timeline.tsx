// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/deletion/Timeline.css";

import type { channel, ranger } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow, useResize, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { axis, Synnax } from "@synnaxlabs/pluto";
import { dimensions, scale, type Size, TimeRange, TimeStamp } from "@synnaxlabs/x";
import {
  type PointerEvent,
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  useEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { type Bar, loadBars, useLoaded } from "@/platform/framer/deletion/data";
import { BarCard, RangeCard } from "@/platform/framer/deletion/HoverCard";
import {
  CHIP_WIDTH,
  createLayout,
  type DrawnRange,
  drawRanges,
  type Edge,
  EDGES,
  type Layout,
  perPixel,
  place,
  placeChips,
  type Point,
  rangeAt,
  timeAt,
  xOf,
} from "@/platform/framer/deletion/layout";
import { Plot } from "@/platform/framer/deletion/Plot";
import { RangeBar } from "@/platform/framer/deletion/RangeBar";
import {
  between,
  clamp,
  nameTime,
  pan,
  snap,
  toTimeRange,
  type View,
  viewFor,
  viewOf,
  without,
  zoom,
} from "@/platform/framer/deletion/time";

const B = "delete-timeline";

/** How close in pixels the pointer takes an edge or a handle. */
const REACH = 7;
const DRAG_START = 3;
const CHIP_TOP = 4;
const ZOOM_MS = 150;
const ZOOM_IN = 0.4;
const ZOOM_OUT = 2.5;
const WHEEL_ZOOM = 0.003;
const NO_BARS: Bar[] = [];

const ticksOf = ({ view, left, right }: Layout): axis.Tick[] =>
  axis.newTickFactory({ type: "time" }).create({
    decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(view.start, view.end),
    size: right - left,
  });

const pointIn = (
  frame: RefObject<HTMLDivElement | null>,
  { clientX, clientY }: { clientX: number; clientY: number },
): Point => {
  if (frame.current == null) return { x: 0, y: 0 };
  const { left, top } = frame.current.getBoundingClientRect();
  return { x: clientX - left, y: clientY - top };
};

const keyOf = ({ start, end }: View): string => `${start} ${end}`;

interface Drag {
  /** Where the press was. */
  x: number;
  /** The end of the time that stays while the other one moves. */
  anchor: TimeStamp;
  /** The handle that moves. Absent when the drag chooses a new time. */
  edge?: Edge;
  moved: boolean;
}

export interface TimelineProps {
  channels: channel.Key[];
  /** The time from the first saved sample to the last. */
  stored: TimeRange;
  ranges: DrawnRange[];
  /** The size of the data in each range. */
  sizes: ReadonlyMap<ranger.Key, Size>;
  timeRange: TimeRange | null;
  keepRanges: boolean;
  /** Whether a press sets only the end of the time. */
  setsEnd: boolean;
  /** The range to zoom to. Without it, the timeline shows all the data. */
  focus?: TimeRange;
  /** The edge whose field is under the pointer or has the focus. */
  lit?: Edge;
  /** The range under the pointer, here or in a list beside the timeline. */
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
  onPick: (key: ranger.Key) => void;
  /** Called with the new time, and with the edge that moved when only one did. */
  onChange: (timeRange: TimeRange, edge?: Edge) => void;
}

/**
 * Shows the saved data over time: a bar of size for each step, with the ranges above. A
 * drag, or a click on a range or a bar, chooses the time that a delete takes.
 */
export const Timeline = ({
  channels,
  stored,
  ranges,
  sizes,
  timeRange,
  keepRanges,
  setsEnd,
  focus,
  lit,
  hovered,
  onHover,
  onPick,
  onChange,
}: TimelineProps): ReactElement => {
  const client = Synnax.use();
  const now = useNow(Telem.Text.nextMidnight);
  const all = viewFor(stored);
  const home = viewFor(stored, focus);
  const [view, setView] = useState(home);
  const [size, setSize] = useState<dimensions.Dimensions>(dimensions.ZERO);
  const [pointer, setPointer] = useState<Point>();
  const [dragging, setDragging] = useState(false);
  const frame = useRef<HTMLDivElement>(null);
  const motion = useRef(0);
  const drag = useRef<Drag>(null);
  // The dialog scales in, so its box on screen starts out smaller than its layout.
  const resizeRef = useResize<HTMLDivElement>((_, el) =>
    setSize({ width: el.clientWidth, height: el.clientHeight }),
  );

  const strip = place(ranges);
  const layout = createLayout(view, strip.height, size.width, size.height);
  const width = layout.right - layout.left;
  const loaded = useLoaded(
    client == null || width === 0
      ? null
      : `${channels.join()} ${view.start} ${view.end} ${width} ${strip.ranges.length}`,
    async () => await loadBars(client!, channels, view, width, strip.ranges),
  );

  const zoomTo = (to: View): void => {
    cancelAnimationFrame(motion.current);
    const from = view;
    const began = performance.now();
    const advance = (at: number): void => {
      const t = Math.min(1, (at - began) / ZOOM_MS);
      setView(between(from, to, 1 - (1 - t) ** 3));
      if (t < 1) motion.current = requestAnimationFrame(advance);
    };
    motion.current = requestAnimationFrame(advance);
  };
  useEffect(() => () => cancelAnimationFrame(motion.current), []);

  // A short range is a hairline in months of data, so the view follows the picked one.
  const homeKey = keyOf(home);
  const lastHome = useRef(homeKey);
  useEffect(() => {
    if (lastHome.current === homeKey) return;
    lastHome.current = homeKey;
    zoomTo(home);
  });
  // A time that the user sets here ends the pick. The view stays, so nothing moves
  // under the pointer.
  const change = (next: TimeRange, edge?: Edge): void => {
    lastHome.current = keyOf(all);
    onChange(next, edge);
  };

  const wheelRef = useSyncedRef((e: WheelEvent) => {
    e.preventDefault();
    cancelAnimationFrame(motion.current);
    const { x } = pointIn(frame, e);
    setView((prev) => {
      const at = { ...layout, view: prev };
      if (Math.abs(e.deltaX) > Math.abs(e.deltaY))
        return pan(prev, all, e.deltaX * perPixel(at));
      return zoom(prev, all, Math.exp(e.deltaY * WHEEL_ZOOM), timeAt(at, x));
    });
  });
  // React adds its wheel handlers as passive, and those cannot stop the scroll.
  useEffect(() => {
    const el = frame.current;
    if (el == null) return;
    const handleWheel = (e: WheelEvent) => wheelRef.current(e);
    el.addEventListener("wheel", handleWheel, { passive: false });
    return () => el.removeEventListener("wheel", handleWheel);
  }, [wheelRef]);

  const zoomed = view.start > all.start || view.end < all.end;
  const middle = (view.start + view.end) / 2;
  const isIn = ({ start, end }: View): boolean => end > view.start && start < view.end;
  const bars = (loaded.value?.bars ?? NO_BARS).filter(isIn);
  const drawn = drawRanges(layout, strip.ranges);

  const whole = viewOf(stored);
  const chosen = timeRange == null ? null : viewOf(timeRange);
  // A time with no start or no end, such as "Before", has no handle there.
  const handles: Partial<Record<Edge, number>> = {};
  if (timeRange != null && chosen != null) {
    const shown = clamp(chosen, whole);
    const isInView = (time: number): boolean => time >= view.start && time <= view.end;
    if (!timeRange.start.equals(TimeStamp.MIN) && isInView(shown.start))
      handles.start = xOf(layout, shown.start);
    if (!timeRange.end.equals(TimeStamp.MAX) && isInView(shown.end))
      handles.end = xOf(layout, shown.end);
  }
  const chips = placeChips(layout, handles);
  const taken =
    chosen == null ? [] : without(clamp(chosen, view), keepRanges ? strip.ranges : []);

  const handleAt = ({ x }: Point): Edge | undefined =>
    EDGES.find((edge) => {
      const at = handles[edge];
      return at != null && Math.abs(at - x) <= REACH;
    });
  const barAt = ({ x, y }: Point): Bar | undefined => {
    const { left, right, top, bottom } = layout;
    if (y < top || y > bottom || x < left || x > right) return undefined;
    const time = timeAt(layout, x);
    return bars.find(({ start, end }) => time >= start && time < end);
  };
  const timeOf = ({ x }: Point): TimeStamp => {
    const edges = [stored, ...ranges.map((r) => r.timeRange), ...bars.map(toTimeRange)];
    return snap(
      Math.min(Math.max(timeAt(layout, x), whole.start), whole.end),
      edges.flatMap(({ start, end }) => [start, end]),
      REACH * perPixel(layout),
    );
  };

  const handlePointerDown = (e: PointerEvent<HTMLDivElement>): void => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    const point = pointIn(frame, e);
    const { x } = point;
    if (setsEnd && point.y >= layout.top) {
      drag.current = { x, anchor: TimeStamp.MIN, edge: "end", moved: true };
      setDragging(true);
      change(new TimeRange(TimeStamp.MIN, timeOf(point)), "end");
      return;
    }
    const edge = handleAt(point);
    let anchor = timeOf(point);
    if (timeRange != null && edge != null)
      anchor = edge === "start" ? timeRange.end : timeRange.start;
    drag.current = { x, anchor, edge, moved: false };
  };
  const handlePointerMove = (e: PointerEvent<HTMLDivElement>): void => {
    const point = pointIn(frame, e);
    setPointer(point);
    const { current } = drag;
    if (current == null) {
      const over = rangeAt(drawn, point)?.key;
      if (over !== hovered) onHover(over);
      return;
    }
    if (!current.moved && Math.abs(point.x - current.x) < DRAG_START) return;
    current.moved = true;
    setDragging(true);
    const time = timeOf(point);
    const { anchor, edge } = current;
    if (time.equals(anchor)) return;
    change(new TimeRange(time, anchor).makeValid(), edge);
  };
  const endDrag = (): void => {
    drag.current = null;
    setDragging(false);
  };
  const handlePointerUp = (e: PointerEvent<HTMLDivElement>): void => {
    const { current } = drag;
    endDrag();
    if (current == null || current.moved || current.edge != null) return;
    const point = pointIn(frame, e);
    const range = rangeAt(drawn, point);
    if (range != null) {
      // As on a plot, a second click on a range zooms out again.
      if (focus == null || !range.timeRange.equals(focus)) onPick(range.key);
      else zoomTo(zoomed ? all : home);
      return;
    }
    const bar = barAt(point);
    if (bar != null && bar.size > 0) change(toTimeRange(bar));
  };

  const idle = pointer != null && !dragging;
  const over = idle ? barAt(pointer) : undefined;
  const overRange = idle ? rangeAt(drawn, pointer) : undefined;
  const resizes = pointer != null && handleAt(pointer) != null;
  const { value: data, error, retry } = loaded;
  return (
    <Flex.Box y empty full className={CSS.B(B)}>
      <div ref={resizeRef} className={CSS.BE(B, "frame")}>
        <div
          ref={frame}
          role="group"
          aria-label="Saved data over time"
          className={CSS.cls(
            CSS.BE(B, "surface"),
            resizes && CSS.BEM(B, "surface", "resize"),
            overRange != null && !resizes && CSS.BEM(B, "surface", "pick"),
          )}
          onPointerDown={handlePointerDown}
          onPointerMove={handlePointerMove}
          onPointerUp={handlePointerUp}
          onPointerCancel={endDrag}
          onPointerLeave={() => {
            setPointer(undefined);
            if (hovered != null) onHover(undefined);
          }}
        >
          {width > 0 && (
            <Plot
              layout={layout}
              height={size.height}
              bars={bars}
              ranges={drawn}
              hovered={hovered}
              over={over}
              taken={taken}
              bounded={timeRange != null && !timeRange.equals(TimeRange.MAX)}
              keepRanges={keepRanges}
              handles={handles}
              lit={lit}
              chips={chips}
              ticks={ticksOf(layout)}
            />
          )}
          {width > 0 &&
            drawn.map((bar) => (
              <RangeBar
                key={bar.range.key}
                layout={layout}
                bar={bar}
                hovered={bar.range.key === hovered}
                dimmed={hovered != null && bar.range.key !== hovered}
              />
            ))}
          {chosen != null &&
            chips.map(({ edge, left }) => (
              <span
                key={edge}
                className={CSS.BE(B, "chip")}
                style={{ left, top: layout.bottom + CHIP_TOP, width: CHIP_WIDTH }}
              >
                {nameTime(chosen[edge], perPixel(layout), now)}
              </span>
            ))}
          {idle && overRange != null && (
            <RangeCard
              pointer={pointer}
              {...size}
              range={overRange}
              saved={sizes.get(overRange.key)}
            />
          )}
          {idle && over != null && data != null && (
            <BarCard
              pointer={pointer}
              {...size}
              bar={over}
              step={data.step}
              ranges={strip.ranges.filter(
                ({ start, end }) => start < over.end && end > over.start,
              )}
              now={now}
            />
          )}
        </div>
      </div>
      <Flex.Box x align="center" justify="between" className={CSS.BE(B, "foot")}>
        <Flex.Box x align="center" gap="large">
          {error == null ? (
            <Text.Text level="small" color={9}>
              Saved data{data != null && ` per ${data.step.name}`}
            </Text.Text>
          ) : (
            <>
              <Text.Text level="small" status="error">
                Failed to read the saved data
              </Text.Text>
              <Button.Button size="small" variant="text" onClick={retry}>
                Try again
              </Button.Button>
            </>
          )}
          {error == null && chosen != null && (
            <>
              <Legend goes>Will be deleted</Legend>
              <Legend>Stays</Legend>
            </>
          )}
        </Flex.Box>
        <Flex.Box x align="center" gap="large">
          <Text.Text level="small" color={9} className={CSS.BE(B, "hint")}>
            {setsEnd
              ? "Click the timeline to set the date"
              : "Drag to choose a time, or click a range or a bar"}
          </Text.Text>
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
        </Flex.Box>
      </Flex.Box>
    </Flex.Box>
  );
};

interface LegendProps extends PropsWithChildren {
  goes?: boolean;
}

const Legend = ({ goes = false, children }: LegendProps): ReactElement => (
  <Flex.Box x align="center" gap="small">
    <span
      className={CSS.cls(CSS.BE(B, "legend"), goes && CSS.BEM(B, "legend", "goes"))}
    />
    <Text.Text level="small" color={9}>
      {children}
    </Text.Text>
  </Flex.Box>
);
