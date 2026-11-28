// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp, type TimeZone } from "@synnaxlabs/x";

import { Text as TelemText } from "@/telem/text";

/** The instants a typed expression may be anchored on. */
export interface Anchors {
  now: TimeStamp;
  /** The other end of the range the cell belongs to. */
  start?: TimeStamp;
  end?: TimeStamp;
  /** The parent range's start, the `T` in `T+3.2s`. */
  parent?: TimeStamp;
}

const BARE_NUMBER_RE = /^\d+(?:\.\d+)?$/;

export interface ParsedTimeSpan {
  value: TimeSpan;
  /** The form the duration was typed in. */
  kind: "units" | "clock" | "number";
}

/**
 * Parses a duration. Accepts unit runs ("30s", "2h 30m", "1.5h", "500ms", "250us"),
 * clock form ("1:30:00", "0:30", "00:00:30.250"), and a bare number of `unit`.
 * @param unit - the unit of a bare number. Defaults to seconds.
 * @returns the span and the form it took, or null when the text is not a duration.
 */
export const parseTimeSpan = (
  text: string,
  unit: TimeSpan = TimeSpan.SECOND,
): ParsedTimeSpan | null => {
  const trimmed = text.trim();
  if (BARE_NUMBER_RE.test(trimmed))
    return { value: unit.mult(Number(trimmed)), kind: "number" };
  const value = TimeSpan.parse(trimmed);
  if (value == null) return null;
  return { value, kind: trimmed.includes(":") ? "clock" : "units" };
};

const ANCHOR_RE = /^(now|start|end|t)\s*(?:([+-])\s*(.+))?$/i;
const EPOCH_RE = /^\d{9,19}$/;
const ZONE_RE = /^\d{4}-\d{2}-\d{2}[T ].*(Z|[+-]\d{2}:?\d{2})$/;
const TIME_OF_DAY_RE = /^\d{1,2}:\d{2}/;

type EpochUnit = "seconds" | "milliseconds" | "microseconds" | "nanoseconds";

const EPOCH_UNITS: [EpochUnit, TimeSpan][] = [
  ["seconds", TimeSpan.SECOND],
  ["milliseconds", TimeSpan.MILLISECOND],
  ["microseconds", TimeSpan.MICROSECOND],
  ["nanoseconds", TimeSpan.NANOSECOND],
];

const EPOCH_MIN = new TimeStamp(new Date(1980, 0, 1));
const EPOCH_MAX = new TimeStamp(new Date(2100, 0, 1));

/**
 * Reads a run of digits as an epoch. The units sit a factor of 1000 apart and the
 * plausible window spans far less, so at most one unit lands inside it. Digits no unit
 * places there are nanoseconds.
 */
const parseEpoch = (digits: string): ParsedTimeStamp => {
  const n = BigInt(digits);
  for (const [unit, span] of EPOCH_UNITS) {
    const value = new TimeStamp(n * span.valueOf());
    if (value.before(EPOCH_MIN) || value.after(EPOCH_MAX)) continue;
    return { value, kind: "epoch", unit };
  }
  return { value: new TimeStamp(n), kind: "epoch", unit: "nanoseconds" };
};

/**
 * How an expression was read. An anchor's `offset` is signed, and zero for the bare
 * word. `clock` is a time of day alone, placed on today; `date` is a date with or
 * without a time of day.
 */
export type Reading =
  | { kind: "anchor"; anchor: keyof Anchors; offset: TimeSpan }
  | { kind: "epoch"; unit: EpochUnit }
  | { kind: "iso" }
  | { kind: "clock" }
  | { kind: "date" };

type ParsedTimeStamp = { value: TimeStamp } & Reading;

const parseAbsolute = (
  text: string,
  now: TimeStamp,
  timeZone: TimeZone,
): ParsedTimeStamp | null => {
  if (EPOCH_RE.test(text)) return parseEpoch(text);
  if (TIME_OF_DAY_RE.test(text)) {
    const today = now.toPreciseString(timeZone).slice(0, 10);
    const value = TimeStamp.parse(`${today} ${text}`, timeZone);
    return value == null ? null : { value, kind: "clock" };
  }
  const value = TimeStamp.parse(text, timeZone);
  if (value == null) return null;
  return { value, kind: ZONE_RE.test(text) ? "iso" : "date" };
};

/** Why a typed expression did not resolve. */
export type ParseFailure = "invalid" | "no-parent" | "no-anchor";

export type ParseResult =
  ({ ok: true } & ParsedTimeStamp) | { ok: false; reason: ParseFailure };

/**
 * Parses an instant: an anchor word (`now`, `start`, `end`, `T`) with an optional
 * signed duration, an absolute date-time (`2026-08-23 14:05:00.250`), a time of day
 * meaning today (`14:05`, `2:05 pm`), an ISO string with a zone, or an epoch in
 * seconds, milliseconds, or nanoseconds.
 * @param timeZone - the zone of a date or time of day that names none.
 */
export const parseTimeStamp = (
  text: string,
  anchors: Anchors,
  timeZone: TimeZone = "local",
): ParseResult => {
  const trimmed = text.trim();
  if (trimmed.length === 0) return { ok: false, reason: "invalid" };
  const anchored = ANCHOR_RE.exec(trimmed);
  if (anchored != null) {
    const [, word, sign, spanText] = anchored;
    const key = word.toLowerCase();
    const anchor: keyof Anchors = key === "t" ? "parent" : (key as keyof Anchors);
    const base = anchors[anchor];
    if (base == null)
      return { ok: false, reason: anchor === "parent" ? "no-parent" : "no-anchor" };
    let offset = TimeSpan.ZERO;
    if (sign != null) {
      const span = parseTimeSpan(spanText);
      if (span == null) return { ok: false, reason: "invalid" };
      offset = sign === "+" ? span.value : span.value.mult(-1);
    }
    return { ok: true, value: base.add(offset), kind: "anchor", anchor, offset };
  }
  const absolute = parseAbsolute(trimmed, anchors.now, timeZone);
  if (absolute == null) return { ok: false, reason: "invalid" };
  return { ok: true, ...absolute };
};

/**
 * Rounds a form value (nanoseconds as a float64) to the nearest step. The step
 * defaults to the microsecond: a float holds about 0.25 us at today's epoch, so finer
 * digits of an instant are noise.
 */
export const roundNumeric = (
  value: number,
  step: TimeSpan = TimeSpan.MICROSECOND,
): bigint => {
  const ns = BigInt(Math.trunc(value));
  const size = step.valueOf();
  const half = size / 2n;
  // bigint division truncates toward zero, so the half step takes the value's sign.
  return ((ns + (ns < 0n ? -half : half)) / size) * size;
};

/** Converts a form value to an instant, rounded by {@link roundNumeric}. */
export const fromNumeric = (value: number): TimeStamp =>
  new TimeStamp(roundNumeric(value));

/**
 * An instant the way a reading names it: `Today 14:05`. Digits below `resolution` are
 * dropped.
 */
export const formatInstant = (
  value: number,
  now: TimeStamp,
  resolution?: TimeSpan,
): string => {
  const ts = fromNumeric(value);
  return `${TelemText.describeDay(ts, now)} ${TelemText.formatTime(ts, resolution)}`;
};

/** A unit of the fixed layout, in caret order. */
export type Unit =
  | "year"
  | "month"
  | "day"
  | "hour"
  | "minute"
  | "second"
  | "millisecond"
  | "microsecond"
  | "nanosecond";

const UNIT_BOUNDARIES: [number, Unit][] = [
  [4, "year"],
  [7, "month"],
  [10, "day"],
  [13, "hour"],
  [16, "minute"],
  [19, "second"],
  [23, "millisecond"],
  [27, "microsecond"],
  [31, "nanosecond"],
];

/** Names the unit the caret sits in for a string from `TimeStamp.toPreciseString`. */
export const unitAt = (caret: number): Unit => {
  for (const [end, unit] of UNIT_BOUNDARIES) if (caret <= end) return unit;
  return "nanosecond";
};

const UNIT_SPANS: Partial<Record<Unit, TimeSpan>> = {
  day: TimeSpan.DAY,
  hour: TimeSpan.HOUR,
  minute: TimeSpan.MINUTE,
  second: TimeSpan.SECOND,
  millisecond: TimeSpan.MILLISECOND,
  microsecond: TimeSpan.MICROSECOND,
  nanosecond: TimeSpan.NANOSECOND,
};

/**
 * Moves an instant by `steps` of `unit`. Months and years move on the calendar of
 * `timeZone`; every other unit is a fixed span.
 */
export const nudge = (
  ts: TimeStamp,
  unit: Unit,
  steps: number,
  timeZone: TimeZone = "local",
): TimeStamp => {
  const span = UNIT_SPANS[unit];
  if (span != null) return ts.add(span.mult(steps));
  if (timeZone === "UTC") {
    if (unit === "year") return ts.setYear(ts.year + steps);
    return ts.setMonth(ts.month + steps);
  }
  if (unit === "year") return ts.setLocalYear(ts.localYear + steps);
  return ts.setLocalMonth(ts.localMonth + steps);
};

/** The short name of `timeZone` at an instant, e.g. "PDT" or "UTC". */
export const zoneName = (ts: TimeStamp, timeZone: TimeZone = "local"): string => {
  const part = new Intl.DateTimeFormat(undefined, {
    timeZoneName: "short",
    timeZone: timeZone === "UTC" ? "UTC" : undefined,
  })
    .formatToParts(ts.date())
    .find((p) => p.type === "timeZoneName");
  return part?.value ?? "";
};
