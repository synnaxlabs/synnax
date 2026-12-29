// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, bounds, box, color } from "@synnaxlabs/x";
import * as z from "zod";

import {
  atTop,
  type Bottom,
  CONTENT_PADDING,
  formatEntry,
  type Lines,
  moveView,
  topOf,
} from "@/log/aether/layout";
import type { LogEntry } from "@/log/aether/telem/types";

/** A paused view, and the wheel that moves it. */
export interface ScrollState extends Bottom {
  // The wheel position, in pixels up from where the pause began.
  wheelPos: number;
  // The wheel position that moved counts from.
  scrollRef: number;
  // The rows the wheel has already moved the view.
  moved: number;
  // Whether the view has moved off the newest entry since the pause began.
  awayFromEnd: boolean;
}

export const ZERO_SCROLL_STATE: ScrollState = {
  offset: 0,
  tail: 0,
  wheelPos: 0,
  scrollRef: 0,
  moved: 0,
  awayFromEnd: false,
};

/** Counts the moves of the wheel from where it is now. */
export const rebase = (scroll: ScrollState): void => {
  scroll.scrollRef = scroll.wheelPos;
  scroll.moved = 0;
  scroll.awayFromEnd = false;
};

/**
 * Moves the view by the rows the wheel moved since its last call, rounded up. At the
 * top, the wheel goes back to prev, so a scroll past the top does not build up.
 * @returns the rows the wheel is up from scrollRef, and whether that count changed.
 */
export const follow = (
  lines: Lines,
  scroll: ScrollState,
  prev: number,
): { dist: number; changed: boolean } => {
  const { lineHeight } = lines;
  const dist = Math.ceil((scroll.wheelPos - scroll.scrollRef) / lineHeight);
  const changed = dist !== scroll.moved;
  moveView(lines, scroll, dist - scroll.moved);
  scroll.moved = dist;
  if (atTop(scroll, topOf(lines))) {
    scroll.wheelPos = prev;
    scroll.moved = Math.ceil((prev - scroll.scrollRef) / lineHeight);
  }
  return { dist, changed };
};

/** @returns the position of the entry, or -1 when it was evicted. */
export const locate = (entries: LogEntry[], entry: LogEntry): number => {
  const time = entry.timestamp.valueOf();
  const lo = array.partitionPoint(
    entries.length,
    (i) => entries[i].timestamp.valueOf() >= time,
  );
  for (let i = lo; i < entries.length; i++) {
    if (entries[i] === entry) return i;
    if (entries[i].timestamp.valueOf() !== time) break;
  }
  return -1;
};

/**
 * A selection end that follows the newest entry, so select-all needs no entry count.
 */
export const SELECT_ALL_END = Number.MAX_SAFE_INTEGER;

/** The entries at the ends of the selection of whole lines, in any order. */
export interface SelectionState {
  selectionStart: number;
  selectionEnd: number;
}

/** @returns the first and last selected entries, or null when nothing is selected. */
export const selectedOf = ({
  selectionStart,
  selectionEnd,
}: SelectionState): [number, number] | null => {
  if (selectionStart < 0 || selectionEnd < 0) return null;
  return [
    Math.min(selectionStart, selectionEnd),
    Math.max(selectionStart, selectionEnd),
  ];
};

/**
 * @returns the row at y in the region, counted from the top, or null when there are
 * no rows. A point above or below the rows hits the top or bottom row.
 */
export const rowAt = (
  { lineHeight, region }: Lines,
  rows: number,
  y: number,
): number | null => {
  if (rows === 0) return null;
  const index = Math.floor((y - box.top(region) - CONTENT_PADDING) / lineHeight);
  return bounds.clamp({ lower: 0, upper: rows - 1 }, index);
};

/** @returns how far y is above the region (negative) or below it (positive). */
export const pastEdge = (region: box.Box, y: number): number =>
  Math.min(0, y - box.top(region)) + Math.max(0, y - box.bottom(region));

/**
 * @returns the selection after a press on the line of entry. A click selects the line,
 * or clears it when it alone is selected. A shift-click moves the end of the selection
 * to the line.
 */
export const pressAt = (
  s: SelectionState,
  entry: number,
  shift: boolean,
): SelectionState => {
  if (shift) return { selectionStart: s.selectionStart, selectionEnd: entry };
  const alone = s.selectionStart === entry && s.selectionEnd === entry;
  const target = alone ? -1 : entry;
  return { selectionStart: target, selectionEnd: target };
};

/** The entries at the selection ends and at the bottom of the paused view. */
export interface Anchors {
  start?: LogEntry;
  end?: LogEntry;
  scroll?: LogEntry;
}

/**
 * @returns the anchors of the selection. An end past the last entry anchors to the last
 * entry, unless it is SELECT_ALL_END, which stays open. A select-all leaves its start
 * open too, so it covers the entries that older pages add.
 */
export const anchorsOf = (
  entries: LogEntry[],
  { selectionStart, selectionEnd }: SelectionState,
): Anchors => {
  const last = entries.length - 1;
  const anchor = (i: number): LogEntry | undefined =>
    i === SELECT_ALL_END ? undefined : entries[Math.min(i, last)];
  const all = selectionStart === 0 && selectionEnd === SELECT_ALL_END;
  return { start: all ? undefined : anchor(selectionStart), end: anchor(selectionEnd) };
};

/**
 * @returns the selection moved back onto its anchored entries, or null when it does
 * not change. An end evicted with the oldest entries moves to the oldest entry, and an
 * end evicted with the newest entries moves to the newest entry. A selection with both
 * ends evicted clears.
 */
export const reanchor = (
  entries: LogEntry[],
  { start, end }: Anchors,
  { selectionStart, selectionEnd }: SelectionState,
): SelectionState | null => {
  if (selectionStart < 0 || selectionEnd < 0 || (start == null && end == null))
    return null;
  const newStart = start == null ? selectionStart : locate(entries, start);
  const newEnd = end == null ? selectionEnd : locate(entries, end);
  if (newStart < 0 && newEnd < 0) return { selectionStart: -1, selectionEnd: -1 };
  const newest = entries.at(-1)?.timestamp.valueOf();
  const held = (i: number, anchor: LogEntry | undefined): number => {
    if (i >= 0) return i;
    const evictedNewest =
      anchor != null && newest != null && anchor.timestamp.valueOf() > newest;
    return evictedNewest ? entries.length - 1 : 0;
  };
  const next = {
    selectionStart: held(newStart, start),
    selectionEnd: held(newEnd, end),
  };
  const same =
    next.selectionStart === selectionStart && next.selectionEnd === selectionEnd;
  return same ? null : next;
};

const lineZ = z.object({ text: z.string(), color: z.string() });

/** A selected line as a copy writes it. An empty color follows the theme. */
export interface Line extends z.infer<typeof lineZ> {}

export const selectionZ = z.object({ lines: z.array(lineZ), partial: z.boolean() });

/**
 * The selected lines as a copy writes them. partial is true when the selection is a
 * select-all and the channels store values the log does not hold.
 */
export interface Selection extends z.infer<typeof selectionZ> {}

/** @returns the lines of the entries from first to last as a copy writes them. */
export const copyLines = (
  lines: Lines,
  [first, last]: [number, number],
  valueColors: Record<string, color.Color>,
): Line[] =>
  lines.entries.slice(first, last + 1).map((entry) => {
    const { line, channelKey } = formatEntry(lines, entry, true);
    const lineColor = valueColors[channelKey];
    return { text: line, color: lineColor == null ? "" : color.hex(lineColor) };
  });
