// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/saved/History.css";

import type { channel } from "@synnaxlabs/client";
import { useNow, useResize } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Synnax } from "@synnaxlabs/pluto";
import { dimensions, type Size, type TimeRange } from "@synnaxlabs/x";
import {
  type Dispatch,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
  type SetStateAction,
  useState,
} from "react";

import { labelDays, labelPicked } from "@/feature/channel/saved/labels";
import type { Action } from "@/feature/channel/saved/useActions";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { SavedData } from "@/platform/saved-data";

const B = "channel-saved-history";

const MICROSECOND = 1e3;
const SECOND = 1e9;
const NO_BARS: SavedData.Bar[] = [];

/** How far the pointer moves before a press is a drag. */
const DRAG_SLOP = 3;
const MIN_HEIGHT = 3;
const EDGE = 1.5;

const isWithin = (bar: SavedData.View, view?: SavedData.View): boolean =>
  view != null && bar.start >= view.start && bar.end <= view.end;

/**
 * Whether a bar holds a part of the time. A pick outlives its bars: another width, or
 * new data, cuts the same time into other bars.
 */
const isTouched = (bar: SavedData.View, view?: SavedData.View): boolean =>
  view != null && bar.start < view.end && bar.end > view.start;

const isSame = (a?: SavedData.View, b?: SavedData.View): boolean =>
  a?.start === b?.start && a?.end === b?.end;

/** Where a drag over the bars began. */
interface Drag {
  x: number;
  bar: SavedData.Bar;
}

export interface HistoryProps {
  ch: channel.Channel;
  size: Size;
  stored: TimeRange;
  /** Whether the channel still records, so that the axis ends now. */
  live: boolean;
  /** The time of the bars that the user picked. */
  picked?: SavedData.View;
  onPick: Dispatch<SetStateAction<SavedData.View | undefined>>;
  /** What the menu of the picked bars offers. */
  actions: Action[];
}

/** Shows when a channel saved data, and how much. A click or a drag picks bars. */
export const History = ({
  ch,
  size: total,
  stored,
  live,
  picked,
  onPick,
  actions,
}: HistoryProps): ReactElement => {
  const client = Synnax.use();
  const now = useNow(Telem.Text.nextMidnight);
  const menuProps = Menu.useContextMenu();
  const [size, setSize] = useState<dimensions.Dimensions>(dimensions.ZERO);
  const [pointer, setPointer] = useState<SavedData.Point>();
  const [drag, setDrag] = useState<Drag>();
  const ref = useResize<HTMLDivElement>((_, el) =>
    setSize({ width: el.clientWidth, height: el.clientHeight }),
  );
  const all = SavedData.viewOf(stored);
  // The data ends 1 ns after its newest sample, and a number this large drops that. The
  // sample can be the first of its bar, and one sample alone takes no time.
  const view = {
    start: all.start,
    end: Math.max(all.end + MICROSECOND, all.start + SECOND),
  };
  const { last, error, retry } = SavedData.useLoaded(
    client == null || size.width === 0
      ? null
      : `${ch.key} ${total.valueOf()} ${view.start} ${view.end} ${size.width}`,
    async () => {
      const next = await SavedData.loadBars(client!, [ch.key], view, size.width, []);
      const full = next.bars.filter(({ size }) => size > 0);
      // A pick goes with its data, which a retention rule or another user can delete.
      onPick((prev) => (full.some((bar) => isTouched(bar, prev)) ? prev : undefined));
      return next;
    },
  );
  const bars = last?.bars ?? NO_BARS;
  const layout: SavedData.Layout = {
    // Whole bars at both ends, so each has the same width.
    view: bars.length === 0 ? view : { start: bars[0].start, end: bars.at(-1)!.end },
    left: 0,
    right: size.width,
    top: 0,
    bottom: size.height,
    width: size.width,
  };
  const full = bars.filter(({ size }) => size > 0);
  const most = Math.max(0, ...full.map(({ size }) => size));
  /** Keeps x on the bars, because a drag can leave them. */
  const inside = (x: number): number => Math.min(Math.max(x, 0), size.width - 1);
  const barAt = (x: number): SavedData.Bar | undefined =>
    SavedData.barAt(layout, bars, inside(x));
  const pick = (from: SavedData.Bar, to: SavedData.Bar): void => {
    const time = {
      start: Math.min(from.start, to.start),
      end: Math.max(from.end, to.end),
    };
    // A pick starts and ends with data, so its time says when the data is.
    const taken = full.filter((bar) => isWithin(bar, time));
    const next =
      taken.length === 0
        ? undefined
        : { start: taken[0].start, end: taken.at(-1)!.end };
    // Most moves of a drag stay on the same bars.
    if (!isSame(next, picked)) onPick(next);
  };
  const handleDown = (e: PointerEvent<HTMLDivElement>): void => {
    if (e.button !== 0) return;
    const { x } = SavedData.pointIn(e);
    const bar = barAt(x);
    if (bar == null) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    if (isSame(picked, bar)) return onPick(undefined);
    setDrag({ x, bar });
    pick(bar, bar);
  };
  const handleMove = (e: PointerEvent<HTMLDivElement>): void => {
    const point = SavedData.pointIn(e);
    setPointer(point);
    if (drag == null) return;
    const bar = barAt(point.x);
    if (bar != null) pick(drag.bar, bar);
  };
  const handleContextMenu = (e: MouseEvent<HTMLDivElement>): void => {
    const bar = barAt(SavedData.pointIn(e).x);
    // With no data at the pointer, the menu is that of the page.
    if (bar == null || bar.size === 0) return;
    setPointer(undefined);
    if (!isWithin(bar, picked)) pick(bar, bar);
    menuProps.open(e);
  };
  let over: SavedData.Bar | undefined;
  if (pointer != null && drag == null) over = SavedData.barAt(layout, full, pointer.x);
  let band = picked == null ? undefined : SavedData.extentOf(layout, picked);
  if (drag != null && pointer != null && Math.abs(pointer.x - drag.x) >= DRAG_SLOP) {
    const x = inside(pointer.x);
    band = { left: Math.min(drag.x, x), right: Math.max(drag.x, x) };
  }
  const labeled = { layout, view: all, live, now };
  const { from, to, dates } =
    picked == null || last == null
      ? labelDays(labeled, full)
      : labelPicked(labeled, picked, last.step);
  return (
    <div className={CSS.B(B)}>
      <Menu.ContextMenu
        menu={() => (
          <ContextMenu.Menu>
            {actions.map(({ key, name, icon, onClick }) => (
              <Menu.Item key={key} itemKey={key} onClick={onClick}>
                {icon}
                {name}
              </Menu.Item>
            ))}
            <Menu.Divider />
            <ContextMenu.ReloadConsoleItem />
          </ContextMenu.Menu>
        )}
        {...menuProps}
      >
        <div
          ref={ref}
          role="group"
          aria-label="Saved data over time"
          tabIndex={-1}
          className={CSS.BE(B, "surface")}
          onContextMenu={handleContextMenu}
          onPointerDown={handleDown}
          onPointerMove={handleMove}
          onPointerUp={() => setDrag(undefined)}
          onPointerCancel={() => setDrag(undefined)}
          onPointerLeave={() => setPointer(undefined)}
          onKeyDown={({ key }) => key === "Escape" && onPick(undefined)}
        >
          {last != null && (
            <svg width={size.width} height={size.height}>
              {band != null && (
                <SavedData.Block
                  layout={layout}
                  extent={band}
                  className={CSS.BE(B, "band")}
                />
              )}
              {full.map((bar) => {
                const { left, right } = SavedData.extentOf(layout, bar);
                const height = Math.max(MIN_HEIGHT, (bar.size / most) * size.height);
                const place = {
                  x: left,
                  y: size.height - height,
                  width: Math.max(1, right - left - 1),
                };
                return (
                  <g
                    key={bar.start}
                    className={CSS.cls(
                      CSS.BE(B, "bar"),
                      (isTouched(bar, picked) || bar === over) &&
                        CSS.BEM(B, "bar", "lit"),
                    )}
                  >
                    <rect {...place} height={height} />
                    <rect {...place} height={EDGE} />
                  </g>
                );
              })}
              {band != null &&
                [band.left, band.right].map((at, i) => {
                  const x = SavedData.crisp(inside(at));
                  return (
                    <line
                      key={i}
                      x1={x}
                      x2={x}
                      y1={0}
                      y2={size.height}
                      className={CSS.BE(B, "edge")}
                    />
                  );
                })}
            </svg>
          )}
          {last == null && error != null && (
            <SavedData.Blank>
              <SavedData.Failure error={error} retry={retry} />
            </SavedData.Blank>
          )}
          {over != null && last != null && (
            <SavedData.Card timeline={{ pointer, size }} tall>
              <strong>{SavedData.nameBin(over, last.step, now)}</strong>
              <span>{SavedData.nameSize(over.size)} with timestamps</span>
            </SavedData.Card>
          )}
        </div>
      </Menu.ContextMenu>
      <div className={CSS.BE(B, "times")}>
        <span>{from}</span>
        {dates.map(({ x, text }) => (
          <span
            key={x}
            className={CSS.cls(
              CSS.BE(B, "date"),
              picked != null && CSS.BEM(B, "date", "picked"),
            )}
            style={{ left: x }}
          >
            {text}
          </span>
        ))}
        <span>{to}</span>
      </div>
    </div>
  );
};
