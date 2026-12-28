// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, ranger } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Size, TimeRange, TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactElement, useRef, useState } from "react";

import {
  type Edge,
  EDGES,
  type Handles,
  placeChips,
} from "@/platform/framer/deletion/edges";
import { BarMarks, IN_RANGES, RangeMarks } from "@/platform/framer/deletion/marks";
import { SavedData } from "@/platform/saved-data";

/** How close in pixels the pointer takes an edge or a handle. */
const REACH = 7;
const DRAG_START = 3;
const MAX_NAMES = 4;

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
  ranges: SavedData.DrawnRange[];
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
 * Chooses the time that a delete takes: with a drag on the timeline, or a click on a
 * range or a bar.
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
  const now = useNow(Telem.Text.nextMidnight);
  const [dragging, setDragging] = useState(false);
  const drag = useRef<Drag>(null);
  const all = SavedData.viewFor(stored);
  // A short range is a hairline in months of data, so the view follows the picked one.
  const home = SavedData.viewFor(stored, focus);
  const inRanges = SavedData.union(ranges.map((r) => SavedData.viewOf(r.timeRange)));
  const timeline = SavedData.useTimeline({
    channels,
    all,
    home,
    ranges,
    pieces: inRanges.map((view) => ({ ...view, kind: IN_RANGES })),
  });
  const { layout, bars, pointer } = timeline;
  const { view } = layout;
  // A time that the user sets here ends the pick. The view stays, so nothing moves
  // under the pointer.
  const change = (next: TimeRange, edge?: Edge): void => {
    timeline.hold();
    onChange(next, edge);
  };

  const whole = SavedData.viewOf(stored);
  const chosen = timeRange == null ? null : SavedData.viewOf(timeRange);
  // A time with no start or no end, such as "Before", has no handle there.
  const handles: Handles = {};
  if (timeRange != null && chosen != null) {
    const shown = SavedData.clamp(chosen, whole);
    const isInView = (time: number): boolean => time >= view.start && time <= view.end;
    if (!timeRange.start.equals(TimeStamp.MIN) && isInView(shown.start))
      handles.start = SavedData.xOf(layout, shown.start);
    if (!timeRange.end.equals(TimeStamp.MAX) && isInView(shown.end))
      handles.end = SavedData.xOf(layout, shown.end);
  }
  const chips =
    chosen == null
      ? []
      : placeChips(layout, handles).map(({ edge, left }) => ({
          key: edge,
          left,
          text: SavedData.nameTime(chosen[edge], SavedData.perPixel(layout), now),
        }));
  const taken =
    chosen == null
      ? []
      : SavedData.without([SavedData.clamp(chosen, view)], keepRanges ? inRanges : []);

  const handleAt = ({ x }: SavedData.Point): Edge | undefined =>
    EDGES.find((edge) => {
      const at = handles[edge];
      return at != null && Math.abs(at - x) <= REACH;
    });
  const timeOf = ({ x }: SavedData.Point): TimeStamp => {
    const edges = [
      stored,
      ...ranges.map((r) => r.timeRange),
      ...bars.map(SavedData.toTimeRange),
    ];
    return SavedData.snap(
      Math.min(Math.max(SavedData.timeAt(layout, x), whole.start), whole.end),
      edges.flatMap(({ start, end }) => [start, end]),
      REACH * SavedData.perPixel(layout),
    );
  };

  const handlePointerDown: SavedData.PointerHandler = (point, e) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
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
  const handlePointerMove = (point: SavedData.Point): boolean => {
    const { current } = drag;
    if (current == null) return false;
    if (!current.moved && Math.abs(point.x - current.x) < DRAG_START) return true;
    current.moved = true;
    setDragging(true);
    const time = timeOf(point);
    const { anchor, edge } = current;
    if (!time.equals(anchor)) change(new TimeRange(time, anchor).makeValid(), edge);
    return true;
  };
  const endDrag = (): void => {
    drag.current = null;
    setDragging(false);
  };
  const handlePointerUp: SavedData.PointerHandler = (point) => {
    const { current } = drag;
    endDrag();
    if (current == null || current.moved || current.edge != null) return;
    const range = timeline.rangeAt(point);
    if (range != null) {
      // As on a plot, a second click on a range zooms out again.
      if (focus == null || !range.timeRange.equals(focus)) onPick(range.key);
      else timeline.toggleZoom();
      return;
    }
    const bar = timeline.barAt(point);
    if (bar != null && bar.size > 0) change(SavedData.toTimeRange(bar));
  };

  const { overRange, overBar } = timeline;
  const resizes = pointer != null && handleAt(pointer) != null;
  let cursor: SavedData.TimelineProps["cursor"] = "select";
  if (resizes) cursor = "resize";
  else if (overRange != null && !dragging) cursor = "pick";
  const isBounded = timeRange != null && !timeRange.equals(TimeRange.MAX);
  return (
    <SavedData.Timeline
      timeline={timeline}
      cursor={cursor}
      over={dragging ? undefined : overBar}
      hovered={hovered}
      isDimmed={({ key }) => hovered != null && key !== hovered}
      behind={
        <RangeMarks
          timeline={timeline}
          hovered={hovered}
          taken={isBounded ? taken : []}
        />
      }
      bars={<BarMarks timeline={timeline} taken={taken} keepRanges={keepRanges} />}
      handles={EDGES.map((edge) => {
        const x = handles[edge];
        if (x == null) return null;
        return (
          <SavedData.Handle
            key={edge}
            layout={layout}
            x={x}
            color={SavedData.COLORS.goes}
            lit={lit === edge}
          />
        );
      })}
      chips={chips}
      legend={
        chosen != null && (
          <>
            <Text.Text level="small" color={9}>
              <SavedData.Swatch color={SavedData.COLORS.goes}>
                Will be deleted
              </SavedData.Swatch>
            </Text.Text>
            <Text.Text level="small" color={9}>
              <SavedData.Swatch color={SavedData.COLORS.stays}>Stays</SavedData.Swatch>
            </Text.Text>
          </>
        )
      }
      hint={
        setsEnd
          ? "Click the timeline to set the date"
          : "Drag to choose a time, or click a range or a bar"
      }
      onHover={onHover}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={handlePointerUp}
      onPointerCancel={endDrag}
    >
      {!dragging && overRange != null && (
        <SavedData.RangeCard timeline={timeline} range={overRange}>
          {sizes.has(overRange.key) && (
            <span>{sizes.get(overRange.key)?.toString("semantic")} of saved data</span>
          )}
        </SavedData.RangeCard>
      )}
      {!dragging && overBar != null && <HeldCard timeline={timeline} bar={overBar} />}
    </SavedData.Timeline>
  );
};

interface HeldCardProps {
  timeline: SavedData.TimelineState;
  bar: SavedData.Bar;
}

/** The size of a bar, and the ranges in its time. */
const HeldCard = ({ timeline, bar }: HeldCardProps): ReactElement => {
  const ranges = timeline.ranges.filter(
    ({ start, end }) => start < bar.end && end > bar.start,
  );
  return (
    <SavedData.BarCard timeline={timeline} bar={bar}>
      {bar.size > 0 && <span>{new Size(bar.size).toString("semantic")} saved</span>}
      {ranges.slice(0, MAX_NAMES).map(({ key, name, color }) => (
        <SavedData.Swatch key={key} color={color}>
          {name}
        </SavedData.Swatch>
      ))}
      {ranges.length > MAX_NAMES && (
        <span>and {pluralize("more range", ranges.length - MAX_NAMES, true)}</span>
      )}
    </SavedData.BarCard>
  );
};
