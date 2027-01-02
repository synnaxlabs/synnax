// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeSpan,
  type CrudeTimeStamp,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { parseAmount } from "@/input/time/amounts";
import {
  type Anchors,
  isHeld,
  parseTimeSpan,
  parseTimeStamp,
  type Reading,
} from "@/input/time/grammar";
import { parsePhrase } from "@/input/time/phrase";
import { Text } from "@/telem/text";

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

/** Keeps the first reading of each distinct value a timestamp holds, up to the cap. */
const distinct = (items: Suggestion<TimeStamp>[]): Suggestion<TimeStamp>[] => {
  const seen = new Set<bigint>();
  const out: Suggestion<TimeStamp>[] = [];
  for (const item of items) {
    const ns = item.value.valueOf();
    if (seen.has(ns) || !isHeld(item.value)) continue;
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
      return `${offset.abs().toString()} ${word} ${name}`;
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
 * relative to the range, and phrases (`tomorrow at 3pm`, `last monday 8:30`, `5m ago`).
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
  if (exact.ok) {
    // The local layout shows both passes of a repeated hour alike, so the text of the
    // current value reads as that value.
    const isCurrent = current?.toPreciseString("local") === trimmed;
    out.push(stamp(isCurrent ? current : exact.value, describeReading(exact)));
  }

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
        out.push(stamp(shift(current), `${span.toString()} ${word} the current value`));
      if (other != null)
        out.push(stamp(shift(other), `${span.toString()} ${word} ${otherName}`));
      out.push(stamp(shift(now), `${span.toString()} ${word} now`));
    }
  }

  const typedSpan = parseTimeSpan(trimmed);
  let unitRun: TimeSpan | null = null;
  if (typedSpan == null) unitRun = parseAmount(trimmed);
  else if (typedSpan.kind === "units") unitRun = typedSpan.value;
  if (unitRun != null) {
    if (bound === "end" && other != null)
      out.push(stamp(other.add(unitRun), `${unitRun.toString()} after the start`));
    if (bound === "start" && other != null)
      out.push(stamp(other.sub(unitRun), `${unitRun.toString()} before the end`));
    out.push(stamp(now.add(unitRun), `${unitRun.toString()} from now`));
    // `for two hours` runs forward.
    if (!/^for\b/i.test(trimmed))
      out.push(stamp(now.sub(unitRun), `${unitRun.toString()} ago`));
  }

  // The grammar's exact read is authoritative; a phrase only covers what it misses.
  const phrase = exact.ok ? null : parsePhrase(trimmed, now);
  if (phrase == null) return distinct(out);

  const { start, end, calendar, closing } = phrase;
  const name = trimmed.toLowerCase();
  if (end == null)
    out.push(stamp(closing ? start.sub(TimeSpan.MILLISECOND) : start, name));
  else if (calendar) {
    out.push(stamp(start, `start of ${name}`));
    if (bound === "end")
      out.push(stamp(end.sub(TimeSpan.MILLISECOND), `end of ${name}`));
  } else {
    // An end field most likely wants the end of a span such as `next hour`.
    if (bound === "end") out.push(stamp(end, `end of ${name}`));
    out.push(stamp(start, name));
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

// A negative span shows its sign on each part: `-1h -30min`.
const parseNegative = (text: string): TimeSpan | null => {
  if (!text.startsWith("-")) return null;
  const span = TimeSpan.parse(text.replaceAll(/-\s*/g, ""));
  return span == null ? null : span.mult(-1);
};

/**
 * Lists the ways the typed text can be read as a duration: the grammar's exact reading
 * (`2h 30m`, `1:30:00`, `90`), or a duration in words (`an hour and a half`, `2 hours
 * and 30 minutes`).
 * @param unit - the unit of a bare number. Defaults to seconds.
 */
export const suggestTimeSpans = (
  text: string,
  unit: CrudeTimeSpan = TimeSpan.SECOND,
): Suggestion<TimeSpan>[] => {
  const unitSpan = new TimeSpan(unit);
  const trimmed = text.trim();
  const exact = parseTimeSpan(trimmed, unitSpan);
  const value = exact?.value ?? parseNegative(trimmed) ?? parseAmount(trimmed);
  if (value == null) return [];
  const reading = exact?.kind === "number" ? unitName(unitSpan) : "duration";
  return [{ key: value.valueOf().toString(), value, reading }];
};

const INSTANT_LENGTH = TimeSpan.HOUR;

/**
 * Reads the text as one time range. It reads a start and a length (`2h ago for 1h`),
 * a start until now (`since 8am`), two ends (`3h ago to 1h ago`, `13:00 to 14:00
 * yesterday`), and phrases (`yesterday from 1pm to 2pm`, `nov 17 9am-10am`). A day,
 * week, or month covers all of it. A time of day alone, a day of the week (`monday`),
 * and a date with no year (`dec 30`, `june`, `q4`, `christmas`) are the last one that
 * started before now. A day of the week with a date (`friday aug 21`) can be to come.
 * An instant alone (`1h ago`) starts an hour that ends at now at the latest.
 * @returns the range, or null when the whole text is not one range of positive length.
 */
export const suggestTimeRange = (
  text: string,
  crudeNow: CrudeTimeStamp,
): TimeRange | null => {
  const now = Text.toLocal(crudeNow);
  const phrase = parsePhrase(text, now, { past: true });
  if (phrase == null) return null;
  const { start } = phrase;
  const end = phrase.end ?? TimeStamp.min(start.add(INSTANT_LENGTH), now);
  if (!isHeld(start) || !isHeld(end)) return null;
  return end.after(start) ? new TimeRange(start, end) : null;
};
