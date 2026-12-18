// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { log } from "@synnaxlabs/client";
import {
  bounds,
  box,
  type TimeRange,
  TimeSpan,
  TimeStamp,
  type TimeZone,
} from "@synnaxlabs/x";

import { type Format, NAME_GAP, textOf } from "@/log/aether/format";
import type { LogEntry } from "@/log/aether/telem/types";

export const CONTENT_PADDING = 6;
export const SCROLLBAR_WIDTH = 6;
// The fewest characters of a value beside its prefix. With less room, the value starts
// on the row below its prefix and uses the full width.
const MIN_VALUE_COLUMNS = 16;

/** The entries of a log, and the settings that set them as rows of text. */
export interface Lines {
  entries: LogEntry[];
  region: box.Box;
  charWidth: number;
  lineHeight: number;
  timestampPrecision: number;
  channelNamesHidden: boolean;
  timestampsHidden: boolean;
  timeZone: TimeZone;
  // The format of each channel's values.
  formats: Record<string, Format>;
  // The name of each channel, alias first, and the padding that aligns the names.
  displayNames: Record<string, string>;
  namePadding: Record<string, string>;
  // The row starts of each value with wide characters. They change only with the
  // width.
  wideRows: WeakMap<LogEntry, { columns: number; starts: number[] }>;
}

/**
 * @returns the name of each channel, alias first, and the padding that aligns the
 * names to one width.
 */
export const namesOf = (
  channels: log.ChannelEntry[],
  channelNames: Record<string, string>,
): Pick<Lines, "displayNames" | "namePadding"> => {
  const displayNames: Record<string, string> = {};
  for (const { channel, alias } of channels)
    displayNames[channel] = alias || channelNames[channel] || String(channel);
  const maxLen = Math.max(0, ...Object.values(displayNames).map((n) => n.length));
  const namePadding: Record<string, string> = {};
  for (const [key, name] of Object.entries(displayNames))
    namePadding[key] = " ".repeat(maxLen - name.length);
  return { displayNames, namePadding };
};

/** The text of an entry, as its line shows it. */
export interface Formatted {
  prefix: string;
  value: string;
  line: string;
  channelKey: string;
}

/**
 * One line of pixels on screen. A wrapped entry has one row per piece of its value,
 * which starts at start in whole, the entry's value. A day row shows its text in
 * prefix, above entry.
 */
export interface Row {
  entry: number;
  prefix: string;
  value: string;
  whole: string;
  start: number;
  // Whether whole holds a character two columns wide.
  wide: boolean;
  channelKey: string;
  first: boolean;
  day?: boolean;
}

// How an entry splits into rows. The first lead rows hold no value.
interface EntryLayout {
  entry: number;
  prefix: string;
  value: string;
  channelKey: string;
  indent: string;
  columns: number;
  lead: number;
  rows: number;
  // starts holds where each row of a value with wide characters starts.
  starts?: number[];
}

const SECOND_NANOS = TimeSpan.SECOND.valueOf();

const lineTime = (stamp: TimeStamp, precision: number, timeZone: TimeZone): string => {
  const nanos = ((stamp.valueOf() % SECOND_NANOS) + SECOND_NANOS) % SECOND_NANOS;
  const time = new TimeStamp(stamp.valueOf() - nanos).toString("time", timeZone);
  if (precision === 0) return time;
  return `${time}.${String(nanos).padStart(9, "0").slice(0, precision)}`;
};

const DAY_OPTIONS: Intl.DateTimeFormatOptions = {
  weekday: "short",
  month: "short",
  day: "numeric",
  year: "numeric",
};

const DAY_FORMATS: Record<TimeZone, Intl.DateTimeFormat> = {
  local: new Intl.DateTimeFormat("en-US", DAY_OPTIONS),
  UTC: new Intl.DateTimeFormat("en-US", { ...DAY_OPTIONS, timeZone: "UTC" }),
};

const dayText = ({ timestamp }: LogEntry, timeZone: TimeZone): string =>
  DAY_FORMATS[timeZone].format(new TimeStamp(timestamp).milliseconds);

const sameDay = (a: LogEntry, b: LogEntry, timeZone: TimeZone): boolean =>
  new TimeStamp(a.timestamp).isSameDay(new TimeStamp(b.timestamp), timeZone);

// East Asian characters and surrogate pairs, such as an emoji, take two columns of a
// monospace font.
const WIDE = /[ᄀ-ᅟ⺀-꓏가-힣豈-﫿︰-﹯＀-｠￠-￦\ud800-\udbff]/;

const isLowSurrogate = (code: number): boolean => code >= 0xdc00 && code <= 0xdfff;

// Returns the width of the character at i in columns. The second half of a surrogate
// pair takes none, since the first half takes both.
const widthAt = (value: string, i: number): number => {
  if (isLowSurrogate(value.charCodeAt(i))) return 0;
  return WIDE.test(value[i]) ? 2 : 1;
};

/**
 * @returns the column of the character at index in the row's value, counted from the
 * left of the row. A negative number draws its sign one column left of the value.
 */
export const columnOf = (row: Row, index: number): number => {
  const sign = row.first && row.value[0] === "-" ? -1 : 0;
  let columns = index;
  if (row.wide) {
    columns = 0;
    for (let i = 0; i < index; i++) columns += widthAt(row.value, i);
  }
  return row.prefix.length + sign + columns;
};

/**
 * @returns the index in the row's value of the character boundary nearest column, or
 * -1 when column is left of the value.
 */
export const indexAt = (row: Row, column: number): number => {
  let at = columnOf(row, 0);
  if (column < at) return -1;
  let i = 0;
  for (; i < row.value.length; i++) {
    const width = widthAt(row.value, i);
    if (width > 0 && column < at + width / 2) break;
    at += width;
  }
  // A boundary never splits a surrogate pair.
  return i < row.value.length && isLowSurrogate(row.value.charCodeAt(i)) ? i + 1 : i;
};

// Returns where each row of a value with wide characters starts. A row never splits a
// surrogate pair.
const startsOf = (value: string, columns: number): number[] => {
  const starts = [0];
  let used = 0;
  for (let i = 0; i < value.length; i++) {
    if (isLowSurrogate(value.charCodeAt(i))) continue;
    const width = WIDE.test(value[i]) ? 2 : 1;
    if (used > 0 && used + width > columns) {
      starts.push(i);
      used = 0;
    }
    used += width;
  }
  return starts;
};

/**
 * @returns the text of the entry. A dated prefix adds the date, as a copy writes it.
 * channelNamesHidden comes from the settings, since a scan of every entry would double
 * the work of each frame.
 */
export const formatEntry = (
  lines: Lines,
  entry: LogEntry,
  dated = false,
): Formatted => {
  const { channelNamesHidden, timestampsHidden, timeZone } = lines;
  const chKeyStr = String(entry.channelKey);
  const ts = !timestampsHidden
    ? lineTime(new TimeStamp(entry.timestamp), lines.timestampPrecision, timeZone)
    : "";
  const value = textOf(entry.value, lines.formats[chKeyStr]);
  const name = lines.displayNames[chKeyStr] ?? chKeyStr;
  const pad = lines.namePadding[chKeyStr] ?? "";
  let prefix: string;
  if (!timestampsHidden && !channelNamesHidden)
    prefix = `${ts}  ${name}${pad}${NAME_GAP}`;
  else if (!timestampsHidden) prefix = `${ts}   `;
  else if (!channelNamesHidden) prefix = `${name}${pad}${NAME_GAP}`;
  else prefix = "";
  if (dated && ts !== "") {
    const date = new TimeStamp(entry.timestamp).toString("ISODate", timeZone);
    prefix = `${date} ${prefix}`;
  }
  // Continuation lines (\n) keep the prefix's alignment width as whitespace.
  if (entry.continuation) prefix = " ".repeat(prefix.length);
  return { prefix, value, line: prefix + value, channelKey: chKeyStr };
};

/** @returns the rows that fit in the region between its padding. */
export const rowCapacity = ({ region, lineHeight }: Lines): number =>
  Math.floor((box.height(region) - CONTENT_PADDING * 2) / lineHeight);

// Returns the row starts of a wide value, which only change with the width.
const wrapStarts = (
  lines: Lines,
  entry: number,
  value: string,
  columns: number,
): number[] => {
  const key = lines.entries[entry];
  const held = lines.wideRows.get(key);
  if (held?.columns === columns) return held.starts;
  const starts = startsOf(value, columns);
  lines.wideRows.set(key, { columns, starts });
  return starts;
};

// Returns how the entry splits into rows.
const layoutEntry = (lines: Lines, entry: number): EntryLayout => {
  const { prefix, value, channelKey } = formatEntry(lines, lines.entries[entry]);
  const width = box.width(lines.region) - CONTENT_PADDING * 2 - SCROLLBAR_WIDTH;
  const fullColumns = Math.floor(width / lines.charWidth);
  const columns = fullColumns - prefix.length;
  const base = { entry, prefix, value, channelKey };
  const wide = WIDE.test(value);
  const rowsOf = (cols: number): { rows: number; starts?: number[] } => {
    if (value.length === 0) return { rows: 1 };
    if (!wide) return { rows: Math.ceil(value.length / cols) };
    const starts = wrapStarts(lines, entry, value, cols);
    return { rows: starts.length, starts };
  };
  const fits =
    value.length === 0 ||
    (wide
      ? wrapStarts(lines, entry, value, columns).length === 1
      : value.length <= columns);
  if (fits || columns >= MIN_VALUE_COLUMNS)
    return {
      ...base,
      indent: " ".repeat(prefix.length),
      columns,
      lead: 0,
      ...rowsOf(columns),
    };
  const ownColumns = Math.max(1, fullColumns);
  const own = rowsOf(ownColumns);
  return {
    ...base,
    indent: "",
    columns: ownColumns,
    lead: 1,
    ...own,
    rows: 1 + own.rows,
  };
};

/** @returns whether the rows of every entry fit in the view with rows to spare. */
export const unfilled = (lines: Lines): boolean => {
  const capacity = rowCapacity(lines);
  let rows = 0;
  for (let i = 0; i < lines.entries.length && rows < capacity; i++)
    rows += layoutEntry(lines, i).rows + (startsDay(lines, i) ? 1 : 0);
  return rows < capacity;
};

/** @returns the count of rows the entry takes, less its day row. */
export const rowsOf = (lines: Lines, entry: number): number =>
  layoutEntry(lines, entry).rows;

const rowOf = (layout: EntryLayout, row: number): Row => {
  const { entry, prefix, value, channelKey, indent, columns, lead, starts } = layout;
  const at = (row - lead) * columns;
  const start = starts != null ? starts[row - lead] : at;
  const end = starts != null ? starts[row - lead + 1] : at + columns;
  return {
    entry,
    prefix: row === 0 ? prefix : indent,
    value: row < lead ? "" : value.slice(start, end),
    whole: value,
    start: row < lead ? 0 : start,
    wide: starts != null,
    channelKey,
    first: row === 0,
  };
};

// Returns whether a day row sits above the entry. Times with no date need no day.
const startsDay = (lines: Lines, entry: number): boolean => {
  if (lines.timestampsHidden) return false;
  const { entries, timeZone } = lines;
  return entry === 0 || !sameDay(entries[entry], entries[entry - 1], timeZone);
};

const dayRow = (lines: Lines, entry: number): Row => ({
  entry,
  prefix: dayText(lines.entries[entry], lines.timeZone),
  value: "",
  whole: "",
  start: 0,
  wide: false,
  channelKey: "",
  first: false,
  day: true,
});

// Lays out the rows that fit above the entry at end, less its bottom tail rows, and
// cuts the top entry to fit.
const fitRows = (lines: Lines, end: number, tail: number, capacity: number): Row[] => {
  const rows: Row[] = [];
  let last = tail;
  for (let i = end - 1; i >= 0 && rows.length < capacity; i--) {
    const layout = layoutEntry(lines, i);
    const bottom = layout.rows - 1 - Math.min(last, layout.rows - 1);
    const top = Math.max(0, bottom + 1 - (capacity - rows.length));
    for (let row = bottom; row >= top; row--) rows.push(rowOf(layout, row));
    if (rows.length < capacity && startsDay(lines, i)) rows.push(dayRow(lines, i));
    last = 0;
  }
  return rows.reverse();
};

/**
 * @returns the rows of a view whose bottom is the entry before end, less tail rows of
 * it. The top row always names the day of the rows below it.
 */
export const layoutRows = (lines: Lines, end: number, tail: number): Row[] => {
  const capacity = rowCapacity(lines);
  const rows = fitRows(lines, end, tail, capacity);
  if (lines.timestampsHidden || capacity < 2 || rows.length === 0) return rows;
  if (rows[0].day) return rows;
  const pinned = fitRows(lines, end, tail, capacity - 1);
  if (pinned[0].day) return pinned;
  return [dayRow(lines, pinned[0].entry), ...pinned];
};

/** The bottom of a view: the entry before offset, less its tail rows below the view. */
export interface Bottom {
  offset: number;
  tail: number;
}

/** @returns the view that starts at the first row of the oldest entry. */
export const topOf = (lines: Lines): Bottom => {
  const capacity = rowCapacity(lines);
  let rows = 0;
  for (let end = 1; end <= lines.entries.length; end++) {
    const { rows: entryRows } = layoutEntry(lines, end - 1);
    const total = rows + entryRows + (startsDay(lines, end - 1) ? 1 : 0);
    if (total > capacity) {
      if (total - capacity >= entryRows)
        return { offset: Math.max(1, end - 1), tail: 0 };
      return { offset: end, tail: total - capacity };
    }
    rows = total;
  }
  return { offset: lines.entries.length, tail: 0 };
};

// Returns the bottom of a view as a count of entries, with a part entry for tail.
const position = (lines: Lines, { offset, tail }: Bottom): number => {
  if (tail === 0) return offset;
  return offset - tail / layoutEntry(lines, offset - 1).rows;
};

/** @returns whether the view shows the first row of the oldest entry. */
export const atTop = ({ offset, tail }: Bottom, top: Bottom): boolean =>
  offset < top.offset || (offset === top.offset && tail >= top.tail);

/** Moves the view by rows, up when rows is positive, and stops at either end. */
export const moveView = (lines: Lines, view: Bottom, rows: number): void => {
  const { length } = lines.entries;
  if (view.offset > length) [view.offset, view.tail] = [length, 0];
  if (view.offset > 0)
    view.tail = Math.min(view.tail, layoutEntry(lines, view.offset - 1).rows - 1);
  const top = topOf(lines);
  if (view.offset < top.offset) [view.offset, view.tail] = [top.offset, top.tail];
  for (; rows > 0 && !atTop(view, top); rows--)
    if (view.tail < layoutEntry(lines, view.offset - 1).rows - 1) view.tail++;
    else [view.offset, view.tail] = [view.offset - 1, 0];
  for (; rows < 0 && (view.offset < length || view.tail > 0); rows++)
    if (view.tail > 0) view.tail--;
    else {
      view.offset++;
      view.tail = layoutEntry(lines, view.offset - 1).rows - 1;
    }
};

/** The thumb of a paused view's scrollbar, in the pixels of the region. */
export interface Scrollbar {
  y: number;
  height: number;
}

const SCROLLBAR_RENDER_THRESHOLD = 0.98;
// Floor on the thumb so it stays visible at the entry cap, where the proportional
// height falls below a pixel.
const SCROLLBAR_MIN_HEIGHT = 32;
const UNIT: bounds.Bounds = { lower: 0, upper: 1 };

// Returns where the rows sit in the range, from 0 to 1.
const timeShare = (
  entries: LogEntry[],
  range: TimeRange,
  rows: Row[],
): { top: number; bottom: number } | null => {
  if (rows.length === 0) return null;
  const start = range.start.valueOf();
  const total = Number(range.end.valueOf() - start);
  if (total <= 0) return null;
  const share = (row: Row): number =>
    bounds.clamp(UNIT, Number(entries[row.entry].timestamp.valueOf() - start) / total);
  return { top: share(rows[0]), bottom: share(rows[rows.length - 1]) };
};

/**
 * @returns the thumb of a paused view that shows rows, or null when the view shows
 * nearly every line. When the view spans less than all of the stored times, the thumb
 * places times; else it places entries by count.
 */
export const layoutScrollbar = (
  lines: Lines,
  view: Bottom,
  rows: Row[],
  stored: TimeRange | null | undefined,
): Scrollbar | null => {
  const { entries, region } = lines;
  const regHeight = box.height(region);
  const shown = stored == null ? null : timeShare(entries, stored, rows);
  // A view that spans the stored times can still hide lines, which only line counts
  // can place.
  if (shown != null && shown.bottom - shown.top < SCROLLBAR_RENDER_THRESHOLD) {
    const proportional = (shown.bottom - shown.top) * regHeight;
    const height = Math.min(Math.max(proportional, SCROLLBAR_MIN_HEIGHT), regHeight);
    const outside = shown.top + 1 - shown.bottom;
    const progress = outside <= 0 ? 0 : shown.top / outside;
    return { y: box.top(region) + progress * (regHeight - height), height };
  }
  const totalHeight = Math.ceil(entries.length * lines.lineHeight);
  if (totalHeight <= 0) return null;
  const top = topOf(lines);
  const visible = Math.min(rowCapacity(lines), entries.length);
  // Wrapped rows fit fewer entries on screen, so they shrink the thumb.
  const proportional = (regHeight / totalHeight) * regHeight * (top.offset / visible);
  const upper = regHeight * SCROLLBAR_RENDER_THRESHOLD;
  if (proportional >= upper && top.tail === 0) return null;
  const height = bounds.clamp(
    { lower: Math.min(SCROLLBAR_MIN_HEIGHT, upper), upper },
    proportional,
  );
  // The thumb travels the track less its own height, over the entries that sit
  // outside the viewport. Rows below the view count as a part of their entry.
  const scrollRange = entries.length - position(lines, top);
  const fromEnd = entries.length - position(lines, view);
  const progress = scrollRange <= 0 ? 0 : bounds.clamp(UNIT, fromEnd / scrollRange);
  return {
    y: box.bottom(region) - height - progress * (regHeight - height),
    height,
  };
};
