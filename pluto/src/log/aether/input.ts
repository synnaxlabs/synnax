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
  indexAt,
  type Lines,
  moveView,
  type Row,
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

/**
 * The entries at the ends of the selection, in any order, and the characters of their
 * lines where it starts and ends. A negative character selects the whole lines.
 */
export interface SelectionState {
  selectionStart: number;
  selectionEnd: number;
  selectionStartChar: number;
  selectionEndChar: number;
}

/** A selection of whole lines, with no characters. */
const WHOLE = { selectionStartChar: -1, selectionEndChar: -1 };

/** A character past the end of any line. */
export const LINE_END = Number.MAX_SAFE_INTEGER;

/** A character of the line of an entry, as prefix and value show it. */
export interface Point {
  entry: number;
  char: number;
}

/** The ends of a selection in order. */
export interface Points {
  start: Point;
  end: Point;
}

/**
 * @returns the selection as ordered points, or null when nothing is selected. A
 * selection of whole lines runs from the first character of its first line to
 * LINE_END of its last line.
 */
export const pointsOf = ({
  selectionStart,
  selectionEnd,
  selectionStartChar,
  selectionEndChar,
}: SelectionState): Points | null => {
  if (selectionStart < 0 || selectionEnd < 0) return null;
  if (selectionStartChar < 0 || selectionEndChar < 0)
    return {
      start: { entry: Math.min(selectionStart, selectionEnd), char: 0 },
      end: { entry: Math.max(selectionStart, selectionEnd), char: LINE_END },
    };
  const start = { entry: selectionStart, char: selectionStartChar };
  const end = { entry: selectionEnd, char: selectionEndChar };
  const reversed =
    end.entry < start.entry || (end.entry === start.entry && end.char < start.char);
  return reversed ? { start: end, end: start } : { start, end };
};

/**
 * @returns the character nearest x of the line of entry, which row shows. A day row
 * hits the start of the entry below it.
 */
export const charAt = (lines: Lines, row: Row, entry: LogEntry, x: number): number => {
  if (row.day === true) return 0;
  const column = (x - box.left(lines.region) - CONTENT_PADDING) / lines.charWidth;
  const index = indexAt(row, column);
  if (index < 0 && row.first) return Math.max(0, Math.round(column));
  const { prefix } = formatEntry(lines, entry);
  return prefix.length + row.start + Math.max(0, index);
};

/**
 * @returns the selection after a drag that started at down moves to point. A drag
 * back to its start returns to the line the press selected.
 */
export const dragTo = (
  s: SelectionState,
  down: Point,
  point: Point,
): SelectionState => {
  const start = s.selectionStart;
  const startChar = s.selectionStartChar >= 0 ? s.selectionStartChar : down.char;
  if (point.entry === start && point.char === startChar)
    return { selectionStart: start, selectionEnd: start, ...WHOLE };
  return {
    selectionStart: start,
    selectionStartChar: startChar,
    selectionEnd: point.entry,
    selectionEndChar: point.char,
  };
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
  if (shift) return { selectionStart: s.selectionStart, selectionEnd: entry, ...WHOLE };
  const alone =
    s.selectionStart === entry && s.selectionEnd === entry && s.selectionStartChar < 0;
  const target = alone ? -1 : entry;
  return { selectionStart: target, selectionEnd: target, ...WHOLE };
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
  s: SelectionState,
): SelectionState | null => {
  const { selectionStart, selectionEnd } = s;
  if (selectionStart < 0 || selectionEnd < 0 || (start == null && end == null))
    return null;
  const newStart = start == null ? selectionStart : locate(entries, start);
  const newEnd = end == null ? selectionEnd : locate(entries, end);
  if (newStart < 0 && newEnd < 0)
    return { selectionStart: -1, selectionEnd: -1, ...WHOLE };
  const newest = entries.at(-1)?.timestamp.valueOf();
  // An evicted point moves to the outer edge of the oldest or newest line.
  const held = (i: number, char: number, anchor: LogEntry | undefined): Point => {
    if (i >= 0) return { entry: i, char };
    const evictedNewest =
      anchor != null && newest != null && anchor.timestamp.valueOf() > newest;
    return evictedNewest
      ? { entry: entries.length - 1, char: char < 0 ? char : LINE_END }
      : { entry: 0, char: Math.min(char, 0) };
  };
  const heldStart = held(newStart, s.selectionStartChar, start);
  const heldEnd = held(newEnd, s.selectionEndChar, end);
  const next = {
    selectionStart: heldStart.entry,
    selectionEnd: heldEnd.entry,
    selectionStartChar: heldStart.char,
    selectionEndChar: heldEnd.char,
  };
  const same =
    next.selectionStart === selectionStart &&
    next.selectionEnd === selectionEnd &&
    next.selectionStartChar === s.selectionStartChar &&
    next.selectionEndChar === s.selectionEndChar;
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

/**
 * @returns the selected text of the lines from start to end as a copy writes them. A
 * line cut at its start leaves out the date that a copy adds. A line the selection
 * holds no character of is left out.
 */
export const copyLines = (
  lines: Lines,
  { start, end }: Points,
  valueColors: Record<string, color.Color>,
): Line[] =>
  lines.entries.slice(start.entry, end.entry + 1).flatMap((entry, i) => {
    const from = i === 0 ? start.char : 0;
    const to = start.entry + i === end.entry ? end.char : LINE_END;
    const dated = formatEntry(lines, entry, true);
    let text = dated.line;
    if (from > 0 || to !== LINE_END) {
      const plain = formatEntry(lines, entry);
      // A cut that starts at or past the end of its line holds no character.
      if (to <= from || (from > 0 && from >= plain.line.length)) return [];
      if (from > 0) text = plain.line.slice(from, to);
      else text = text.slice(0, to + dated.prefix.length - plain.prefix.length);
    }
    const lineColor = valueColors[dated.channelKey];
    return [{ text, color: lineColor == null ? "" : color.hex(lineColor) }];
  });

/**
 * @returns whether a copy of the lines from start to end holds no line. Reads at most
 * two lines, since a selection of more holds a whole line between its ends.
 */
export const holdsNothing = (lines: Lines, points: Points): boolean =>
  points.end.entry - points.start.entry < 2 &&
  copyLines(lines, points, {}).length === 0;
