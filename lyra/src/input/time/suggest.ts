// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import {
  type Anchors,
  parseTimeSpan,
  parseTimeStamp,
  type Reading,
} from "@/input/time/grammar";
import {
  expandAbbreviations,
  normalizeDuration,
  parseDuration,
  parsePhrase,
} from "@/input/time/phrase";

/** The end of a range an input holds. Decides what a bare duration or time means. */
export type Bound = "start" | "end";

/** One way the typed text can be read. */
export interface Suggestion<V> {
  key: string;
  value: V;
  /** How the text was read, in the user's words: `5m before now`, `Unix seconds`. */
  reading: string;
}

export interface SuggestOptions {
  anchors: Anchors;
  /** The value the input held when editing began. */
  current?: TimeStamp;
  bound?: Bound;
}

const MAX_SUGGESTIONS = 6;

const ANCHOR_NAMES: Record<keyof Anchors, string> = {
  now: "now",
  start: "the start",
  end: "the end",
  parent: "the parent start",
};

const SIGNED_RE = /^([+-])\s*(.+)$/;

/** Moves `value` to the calendar day of `day`, keeping its time of day. */
const onDayOf = (value: TimeStamp, day: TimeStamp): TimeStamp => {
  const v = value.date();
  const d = day.date();
  const moved = new Date(
    d.getFullYear(),
    d.getMonth(),
    d.getDate(),
    v.getHours(),
    v.getMinutes(),
    v.getSeconds(),
    v.getMilliseconds(),
  );
  return new TimeStamp(moved).add(new TimeSpan(value.valueOf() % 1000000n));
};

const spanWords = (span: TimeSpan): string => span.toString("full") || "0s";

/** Keeps the first reading of each distinct value, up to the cap. */
const distinct = <S extends { value: { valueOf(): bigint } }>(items: S[]): S[] => {
  const seen = new Set<bigint>();
  const out: S[] = [];
  for (const item of items) {
    const ns = item.value.valueOf();
    if (seen.has(ns)) continue;
    seen.add(ns);
    out.push(item);
    if (out.length === MAX_SUGGESTIONS) break;
  }
  return out;
};

const stamp = (value: TimeStamp, reading: string): Suggestion<TimeStamp> => ({
  key: value.valueOf().toString(),
  value,
  reading,
});

const describeReading = (reading: Reading): string => {
  switch (reading.kind) {
    case "anchor": {
      const name = ANCHOR_NAMES[reading.anchor];
      const { offset } = reading;
      if (offset.isZero) return name;
      const word = offset.valueOf() > 0n ? "after" : "before";
      return `${spanWords(offset.abs())} ${word} ${name}`;
    }
    case "epoch":
      return `Unix ${reading.unit}`;
    case "iso":
      return "ISO 8601";
    case "clock":
      return "today";
    case "local":
      return "local time";
  }
};

/**
 * Lists the ways the typed text can be read as an instant, most likely first. The
 * grammar's exact reading leads; then a bare time on the other end's day, durations
 * relative to the range, and natural language (`tomorrow at 3pm`, `last monday 8:30`,
 * `5m ago`).
 */
export const suggestTimeStamps = (
  text: string,
  { anchors, current, bound }: SuggestOptions,
): Suggestion<TimeStamp>[] => {
  const out: Suggestion<TimeStamp>[] = [];
  const trimmed = text.trim();
  if (trimmed.length === 0) return [];
  const { now } = anchors;
  const other = bound === "end" ? anchors.start : anchors.end;
  const otherName = bound === "end" ? "the start" : "the end";

  const exact = parseTimeStamp(trimmed, anchors);
  if (exact.ok) out.push(stamp(exact.value, describeReading(exact)));

  if (exact.ok && exact.kind === "clock") {
    if (other != null && !other.isSameDay(now, "local"))
      out.push(stamp(onDayOf(exact.value, other), `on the day of ${otherName}`));
    if (current != null && !current.isSameDay(now, "local"))
      out.push(stamp(onDayOf(exact.value, current), "on the current day"));
  }

  const signed = SIGNED_RE.exec(trimmed);
  if (signed != null) {
    const [, sign, rest] = signed;
    const span = parseTimeSpan(rest)?.value;
    if (span != null) {
      const word = sign === "+" ? "after" : "before";
      const shift = (base: TimeStamp): TimeStamp =>
        sign === "+" ? base.add(span) : base.sub(span);
      if (current != null)
        out.push(stamp(shift(current), `${spanWords(span)} ${word} the current value`));
      if (other != null)
        out.push(stamp(shift(other), `${spanWords(span)} ${word} ${otherName}`));
      out.push(stamp(shift(now), `${spanWords(span)} ${word} now`));
    }
  }

  const typedSpan = parseTimeSpan(trimmed);
  const unitRun = typedSpan?.kind === "units" ? typedSpan.value : null;
  if (unitRun != null) {
    if (bound === "end" && other != null)
      out.push(stamp(other.add(unitRun), `${spanWords(unitRun)} after the start`));
    if (bound === "start" && other != null)
      out.push(stamp(other.sub(unitRun), `${spanWords(unitRun)} before the end`));
    out.push(stamp(now.add(unitRun), `${spanWords(unitRun)} from now`));
    out.push(stamp(now.sub(unitRun), `${spanWords(unitRun)} ago`));
  }

  // The grammar's exact read is authoritative; phrases only cover what it misses.
  if (exact.ok) return distinct(out);

  const phrase = expandAbbreviations(trimmed).toLowerCase();
  const read = parsePhrase(trimmed, now);
  if (read != null) {
    const { range, whole } = read;
    out.push(stamp(range.start, whole ? `start of ${phrase}` : phrase));
    if (whole && bound === "end")
      out.push(stamp(range.end.sub(TimeSpan.MILLISECOND), `end of ${phrase}`));
    return distinct(out);
  }
  const span = typedSpan == null ? parseDuration(trimmed) : null;
  if (span != null && !span.isZero) {
    if (bound === "end" && other != null)
      out.push(stamp(other.add(span), `${spanWords(span)} after the start`));
    if (bound === "start" && other != null)
      out.push(stamp(other.sub(span), `${spanWords(span)} before the end`));
    out.push(stamp(now.add(span), `${spanWords(span)} from now`));
  }
  return distinct(out);
};

const UNIT_NAMES = new Map<bigint, string>([
  [TimeSpan.NANOSECOND.valueOf(), "nanoseconds"],
  [TimeSpan.MICROSECOND.valueOf(), "microseconds"],
  [TimeSpan.MILLISECOND.valueOf(), "milliseconds"],
  [TimeSpan.SECOND.valueOf(), "seconds"],
  [TimeSpan.MINUTE.valueOf(), "minutes"],
  [TimeSpan.HOUR.valueOf(), "hours"],
  [TimeSpan.DAY.valueOf(), "days"],
]);

const unitName = (unit: TimeSpan): string => {
  const name = UNIT_NAMES.get(unit.valueOf());
  if (name == null) throw new Error(`${unit.toString()} is not a unit of time`);
  return name;
};

/**
 * Lists the ways the typed text can be read as a duration: the grammar's exact
 * reading (`2h 30m`, `1:30:00`, `90`), then natural language (`an hour and a half`,
 * `2 hours and 30 minutes`).
 * @param unit - the unit of a bare number. Defaults to seconds.
 */
export const suggestTimeSpans = (
  text: string,
  unit: TimeSpan = TimeSpan.SECOND,
): Suggestion<TimeSpan>[] => {
  const out: Suggestion<TimeSpan>[] = [];
  const trimmed = text.trim();
  if (trimmed.length === 0) return [];
  const exact = parseTimeSpan(trimmed, unit);
  if (exact != null) {
    const reading = exact.kind === "number" ? unitName(unit) : "duration";
    out.push({ key: exact.value.valueOf().toString(), value: exact.value, reading });
  }
  const phrase = normalizeDuration(trimmed);
  const words = phrase.replace(/\s*(?:\band\b|,)\s*/g, " ");
  const normalized = parseTimeSpan(words, unit)?.value;
  if (normalized != null)
    out.push({
      key: normalized.valueOf().toString(),
      value: normalized,
      reading: phrase,
    });
  return distinct(out);
};

const TIME_OF_DAY_RE =
  /^(?:\d{1,2}:\d{2}\S*(?:\s*[ap]m)?|\d{1,2}\s*[ap]m|noon|midnight)$/i;

interface Side {
  range: TimeRange;
  /** The side names a time of day and no day, as `2pm` does. */
  timeOfDay: boolean;
}

// The same time of day on another day. A day with a clock change is not 24 hours long.
const addDays = (value: TimeStamp, days: number): TimeStamp => {
  const d = value.date();
  const day = new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
  return onDayOf(value, new TimeStamp(day));
};

/** Reads one side of a range: an instant, or a calendar unit with its whole span. */
const readSide = (text: string, now: TimeStamp): Side | null => {
  const trimmed = text.trim();
  const exact = parseTimeStamp(trimmed, { now });
  const range = exact.ok
    ? new TimeRange(exact.value, exact.value)
    : (parsePhrase(trimmed, now)?.range ?? null);
  if (range == null) return null;
  const timeOfDay = TIME_OF_DAY_RE.test(trimmed);
  // A time of day alone is the last one before now, so `10pm` at 01:00 is last night.
  if (!timeOfDay || range.start.beforeEq(now)) return { range, timeOfDay };
  const { start, end } = range;
  return { range: new TimeRange(addDays(start, -1), addDays(end, -1)), timeOfDay };
};

type RangeForm = (text: string, now: TimeStamp) => TimeRange | null;

const FOR_RE = /^(.+?)\s+for\s+(.+)$/i;

/** `2h ago for 1h`, `yesterday 1pm for 30m`. */
const readFor: RangeForm = (text, now) => {
  const match = FOR_RE.exec(text);
  if (match == null) return null;
  const from = readSide(match[1], now);
  const [length] = suggestTimeSpans(match[2]);
  if (from == null || length == null) return null;
  const { start } = from.range;
  return new TimeRange(start, start.add(length.value));
};

const SINCE_RE = /^since\s+(.+)$/i;

/** `since 8am`, `since yesterday`. */
const readSince: RangeForm = (text, now) => {
  const match = SINCE_RE.exec(text);
  if (match == null) return null;
  const from = readSide(match[1], now);
  return from == null ? null : new TimeRange(from.range.start, now);
};

const BETWEEN_RE =
  /^(?:from\s+)?(.+?)(?:\s+(?:to|until|till|through)\s+|\s*→\s*|\s+-\s+)(.+)$/i;

/** `3h ago to 1h ago`, `monday 3pm to tuesday 4pm`, `13:00 to 14:00 yesterday`. */
const readBetween: RangeForm = (text, now) => {
  const match = BETWEEN_RE.exec(text);
  if (match == null) return null;
  const from = readSide(match[1], now);
  const to = readSide(match[2], now);
  if (from == null || to == null) return null;
  let start = from.range.start;
  let end = to.range.end;
  // A time of day alone falls on the day of the other side.
  if (to.timeOfDay && !from.timeOfDay) end = onDayOf(end, start);
  if (from.timeOfDay && !to.timeOfDay) start = onDayOf(start, to.range.start);
  // An end before the start crosses midnight: `10pm to 2am` ends the next day, and
  // `10pm to 2am yesterday` starts the day before.
  const crosses = end.beforeEq(start);
  if (crosses && to.timeOfDay) end = addDays(end, 1);
  else if (crosses && from.timeOfDay) start = addDays(start, -1);
  return new TimeRange(start, end);
};

const INSTANT_LENGTH = TimeSpan.HOUR;

/**
 * `yesterday`, `nov 17 9am-10am`: the span the text names. An instant alone (`1h ago`,
 * `yesterday 1pm`) starts an hour, cut short at now.
 */
const readWhole: RangeForm = (text, now) => {
  const whole = readSide(text, now);
  if (whole == null) return null;
  const { range } = whole;
  if (!range.span.isZero) return range;
  const end = range.start.add(INSTANT_LENGTH);
  return new TimeRange(range.start, end.valueOf() > now.valueOf() ? now : end);
};

const RANGE_FORMS: RangeForm[] = [readFor, readSince, readBetween, readWhole];

/**
 * Reads the text as one time range. It reads a start and a length (`2h ago for 1h`),
 * a start until now (`since 8am`), two ends (`3h ago to 1h ago`, `13:00 to 14:00
 * yesterday`), and phrases (`yesterday from 1pm to 2pm`, `nov 17 9am-10am`). A day,
 * week, or month covers all of it. An instant alone (`1h ago`) starts an hour that
 * ends at now at the latest.
 * @returns the range, or null when the whole text is not one range of positive length.
 */
export const suggestTimeRange = (text: string, now: TimeStamp): TimeRange | null => {
  const trimmed = text.trim();
  for (const read of RANGE_FORMS) {
    const range = read(trimmed, now);
    if (range != null && range.isValid && !range.span.isZero) return range;
  }
  return null;
};
