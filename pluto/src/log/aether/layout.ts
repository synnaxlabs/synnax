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
  DataType,
  notation,
  type TimeRange,
  TimeSpan,
  TimeStamp,
  type TimeZone,
} from "@synnaxlabs/x";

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
  configs: Record<string, log.ChannelEntry>;
  channelDataTypes: Record<string, string>;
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
 * One line of pixels on screen. A wrapped entry has one row per piece of its value. A
 * day row shows its text in prefix, above entry.
 */
export interface Row {
  entry: number;
  prefix: string;
  value: string;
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

const INTEGER = /^-?\d+$/;

// Returns the sample in the number format of its channel. A sample shows as it arrives
// when the channel holds no numbers, its data type has not loaded, or a calculated
// channel changed type after the sample arrived.
const formatNumber = (
  value: string,
  dataType: string | undefined,
  { precision, notation: valueNotation }: log.ChannelEntry,
): string => {
  if (dataType == null) return value;
  const type = new DataType(dataType);
  if (type.isInteger && INTEGER.test(value))
    return notation.stringifyNumber(BigInt(value), precision, valueNotation);
  if (!type.isFloat || value.trim() === "") return value;
  const number = Number(value);
  if (Number.isNaN(number)) return value;
  return notation.stringifyNumber(number, precision, valueNotation);
};

// Returns the value of the entry in the format of its channel.
const valueOf = (lines: Lines, entry: LogEntry, channelKey: string): string => {
  const cfg = lines.configs[channelKey];
  const dataType = lines.channelDataTypes[channelKey];
  if (dataType === "timestamp") {
    const { format, timeZone } = cfg?.timestampConfig ?? {
      format: "preciseDate",
      timeZone: "local",
    };
    try {
      return new TimeStamp(BigInt(entry.value)).toString(format, timeZone);
    } catch {
      // Leave the value as it is if it can't be parsed as a bigint.
      return entry.value;
    }
  }
  if (cfg != null && (cfg.precision != null || cfg.notation !== "standard"))
    return formatNumber(entry.value, dataType, cfg);
  return entry.value;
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
  const value = valueOf(lines, entry, chKeyStr);
  const name = lines.displayNames[chKeyStr] ?? chKeyStr;
  const pad = lines.namePadding[chKeyStr] ?? "";
  let prefix: string;
  if (!timestampsHidden && !channelNamesHidden) prefix = `${ts}  ${name}${pad}   `;
  else if (!timestampsHidden) prefix = `${ts}   `;
  else if (!channelNamesHidden) prefix = `${name}${pad}   `;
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

const rowOf = (layout: EntryLayout, row: number): Row => {
  const { entry, prefix, value, channelKey, indent, columns, lead, starts } = layout;
  const start = (row - lead) * columns;
  const text =
    starts != null
      ? value.slice(starts[row - lead], starts[row - lead + 1])
      : value.slice(start, start + columns);
  return {
    entry,
    prefix: row === 0 ? prefix : indent,
    value: row < lead ? "" : text,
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

/** The bottom of a view: its time, and its entry when the thumb places entries. */
export interface Target {
  time: TimeStamp;
  entry?: LogEntry;
}

/** The thumb of a paused view's scrollbar, in the pixels of the region. */
export interface Scrollbar {
  y: number;
  height: number;
  /** A shaded range on the track, if any. */
  shade: { y: number; height: number } | null;
  /** Maps progress down the track, from 0 to 1, to the bottom of the view. */
  track: (progress: number) => Target;
}

const SCROLLBAR_RENDER_THRESHOLD = 0.98;
// Floor on the thumb so it stays visible at the entry cap, where the proportional
// height falls below a pixel.
const SCROLLBAR_MIN_HEIGHT = 32;
const UNIT: bounds.Bounds = { lower: 0, upper: 1 };

// Returns the time at progress through the range, from 0 at its start to 1.
const timeAt = (range: TimeRange, progress: number): TimeStamp => {
  const start = range.start.valueOf();
  const span = range.end.valueOf() - start;
  const scale = 1_000_000;
  const share = BigInt(Math.round(bounds.clamp(UNIT, progress) * scale));
  return new TimeStamp(start + (span * share) / BigInt(scale));
};

/** What a user does to the scrollbar. */
export interface ScrollbarInput {
  // Where a dragged thumb sits on its track, from 0 to 1, or -1.
  dragProgress: number;
  range: { start: string; end: string } | null;
}

const NO_INPUT: ScrollbarInput = { dragProgress: -1, range: null };

// Returns the part of the track a range shades, or null for a range outside the stored
// times.
const shadeOf = (
  region: box.Box,
  stored: TimeRange,
  range: { start: string; end: string },
  span: number,
  height: number,
): { y: number; height: number } | null => {
  const start = stored.start.valueOf();
  const end = stored.end.valueOf();
  const [rangeStart, rangeEnd] = [BigInt(range.start), BigInt(range.end)];
  if (rangeEnd < start || rangeStart > end) return null;
  const y = (time: bigint): number => {
    const share = Number(time - start) / Number(end - start);
    const progress = bounds.clamp(UNIT, (share - span) / (1 - span));
    return box.top(region) + height / 2 + progress * (box.height(region) - height);
  };
  const top = y(rangeStart);
  return { y: top, height: Math.max(y(rangeEnd) - top, 2) };
};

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
 * places times; else it places entries by count. A drag progress of 0 or more puts the
 * thumb there. A range, as decimal counts of nanoseconds, shades the track where the
 * middle of a dropped thumb seeks into it, when the thumb places times.
 */
export const layoutScrollbar = (
  lines: Lines,
  view: Bottom,
  rows: Row[],
  stored: TimeRange | null | undefined,
  { dragProgress, range }: ScrollbarInput = NO_INPUT,
): Scrollbar | null => {
  const { entries, region } = lines;
  const regHeight = box.height(region);
  const at = (progress: number, height: number): number =>
    box.top(region) +
    (dragProgress >= 0 ? dragProgress : progress) * (regHeight - height);
  const shown = stored == null ? null : timeShare(entries, stored, rows);
  // A view that spans the stored times can still hide lines, which only line counts
  // can place.
  if (
    stored != null &&
    shown != null &&
    shown.bottom - shown.top < SCROLLBAR_RENDER_THRESHOLD
  ) {
    const span = shown.bottom - shown.top;
    const height = Math.min(
      Math.max(span * regHeight, SCROLLBAR_MIN_HEIGHT),
      regHeight,
    );
    const progress = span >= 1 ? 0 : shown.top / (1 - span);
    // Lines can bunch in time, so the top of the track goes to the oldest lines and not
    // to where an even spread would put them.
    const track = (p: number): Target => ({
      time: timeAt(stored, p <= 0 ? 0 : p * (1 - span) + span),
    });
    const shade = range == null ? null : shadeOf(region, stored, range, span, height);
    return { y: at(progress, height), height, track, shade };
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
  const track = (p: number): Target => {
    const end = entries.length - Math.round((1 - p) * scrollRange);
    const entry =
      entries[bounds.clamp({ lower: top.offset, upper: entries.length }, end) - 1];
    return { time: entry.timestamp, entry };
  };
  return { y: at(1 - progress, height), height, track, shade: null };
};
