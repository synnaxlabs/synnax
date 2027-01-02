// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { math } from "@/math";
import type { numeric } from "@/numeric";
import type { primitive } from "@/primitive";
import type { bounds } from "@/spatial";
import type { TimestampFormat, TimeZone } from "@/telem/types.gen";
import {
  type CrudeValueExtension,
  isCrudeValueExtension,
  ValueExtension,
} from "@/telem/value";

const SIMPLE_DAYS_IN_YEAR = 365;
const SIMPLE_DAYS_IN_MONTH = 30;

/** Different string formats for time spans. */
export type TimeSpanStringFormat = "full" | "semantic";

const DATE_RE = /^(\d{4})-(\d{2})-(\d{2})$/;
const NANOSECONDS_RE = /^\s*[+-]?\d+\s*$/;
const TIME_OF_DAY_RE = /^(\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?\s*(am|pm)?$/i;
const ISO_ZONE_RE = /^\d{4}-\d{2}-\d{2}[T ].*(Z|[+-]\d{2}:?\d{2})$/;
// toPreciseString separates the fraction's digit groups with spaces.
const FRACTION_GROUP_GAP_RE = /(?<=\.\d{3}(?: \d{3})?) (?=\d{3})/g;
const LONG_FRACTION_RE = /\.(\d{4,9})/;

const fractionToNanoseconds = (fraction: string | undefined): bigint =>
  fraction == null ? 0n : BigInt(fraction.padEnd(9, "0").slice(0, 9));

// Date rolls a day that does not exist into the next month.
const dayExists = (date: RegExpExecArray): boolean =>
  new Date(
    Date.UTC(Number(date[1]), Number(date[2]) - 1, Number(date[3])),
  ).getUTCDate() === Number(date[3]);

const dateComponentsZ = z.union([
  z.tuple([z.int()]),
  z.tuple([z.int(), z.int().min(1).max(12)]),
  z.tuple([z.int(), z.int().min(1).max(12), z.int().min(1).max(31)]),
]);

/** A triple of numbers representing a date. */
export type DateComponents = z.infer<typeof dateComponentsZ>;

const remainder = <T extends TimeStamp | TimeSpan>(
  value: T,
  divisor: CrudeTimeSpan,
): T => {
  const span = new TimeSpan(divisor);
  if (
    ![
      TimeSpan.DAY,
      TimeSpan.HOUR,
      TimeSpan.MINUTE,
      TimeSpan.SECOND,
      TimeSpan.MILLISECOND,
      TimeSpan.MICROSECOND,
      TimeSpan.NANOSECOND,
    ].some((s) => s.equals(span))
  )
    throw new Error(
      "Invalid argument for remainder. Must be an even TimeSpan or Timestamp",
    );
  const v = value.valueOf() % span.valueOf();
  return (value instanceof TimeStamp ? new TimeStamp(v) : new TimeSpan(v)) as T;
};

// The class passes itself: the build emits `let TimeStamp = class TimeStamp`, and the
// outer name has no value yet while the static fields are built.
const createTimeStampZ = (Class: typeof TimeStamp) =>
  z.union([
    z.instanceof(Class),
    z.object({ value: z.bigint() }).transform((v) => new TimeStamp(v.value)),
    z
      .string()
      .regex(NANOSECONDS_RE)
      .transform((n) => new TimeStamp(BigInt(n))),
    z.number().transform((n) => new TimeStamp(n)),
    z.bigint().transform((n) => new TimeStamp(n)),
    z.date().transform((d) => new TimeStamp(d)),
    z.custom<TimeSpan>((v) => v instanceof TimeSpan).transform((v) => new TimeStamp(v)),
    dateComponentsZ.transform((v) => new TimeStamp(v)),
  ]);
type TimeStampZSchema = ReturnType<typeof createTimeStampZ>;
/** TimeStampZ is the type of {@link timeStampZ}. */
export interface TimeStampZ extends TimeStampZSchema {}

/**
 * A UTC timestamp with nanosecond precision, stored as an int64.
 *
 * @param value - nanoseconds since the Unix epoch, a Date, a `[year, month, day]`
 * {@link DateComponents} triple (midnight UTC, whatever the timeZone; add a TimeSpan
 * for finer resolution), a string of digits in nanoseconds, or a string that
 * {@link TimeStamp.parse} reads.
 * @param timeZone - "UTC" or "local", the zone of a string that names none. Ignored for
 * every other value.
 * @throws {Error} if the value is a string that {@link TimeStamp.parse} cannot read.
 *
 * @example ts = new TimeStamp(TimeSpan.HOUR) // 1 hour after the Unix epoch
 * @example ts = new TimeStamp([2021, 1, 1]) // 1/1/2021 midnight UTC
 * @example ts = new TimeStamp([2021, 1, 1]).add(TimeSpan.HOUR) // 1/1/2021 1am UTC
 * @example ts = new TimeStamp("2021-01-01T12:30:00Z") // 1/1/2021 12:30pm UTC
 * @example ts = new TimeStamp("1609504200000000000") // 1/1/2021 12:30pm UTC
 */
export class TimeStamp
  extends ValueExtension<bigint>
  implements primitive.Stringer, primitive.Hashable
{
  /** @returns the bigint nanosecond value as a string for stable hashing. */
  hash(): string {
    return this.value.toString();
  }

  constructor(value: CrudeTimeStamp, timeZone: TimeZone = "UTC") {
    // Hot paths pass a bigint or a TimeStamp, so they skip the parsing checks.
    if (typeof value === "bigint") super(value);
    else if (value instanceof TimeStamp) super(value.valueOf());
    else if (typeof value === "string" && NANOSECONDS_RE.test(value))
      super(BigInt(value));
    else if (typeof value === "string") {
      const parsed = TimeStamp.parse(value, timeZone);
      if (parsed == null) throw new Error(`unable to parse "${value}" as a timestamp`);
      super(parsed.valueOf());
    } else if (value instanceof Date)
      super(BigInt(value.getTime()) * TimeSpan.MILLISECOND.valueOf());
    else if (Array.isArray(value)) super(TimeStamp.parseDate(value));
    else {
      if (value instanceof Number) value = value.valueOf();
      if (typeof value === "number")
        if (isFinite(value))
          // 2 ** 63 is TimeStamp.MAX read as a number, which rounds up past int64.
          if (value === 2 ** 63) value = math.MAX_INT64;
          else value = Math.trunc(value);
        else {
          if (isNaN(value)) value = 0;
          if (value === Infinity) value = TimeStamp.MAX;
          else value = TimeStamp.MIN;
        }
      if (isCrudeValueExtension(value, "bigint")) value = value.value;
      super(BigInt(value.valueOf()));
    }
  }

  private static parseDate([year = 1970, month = 1, day = 1]: DateComponents): bigint {
    const ms = Date.UTC(year, month - 1, day);
    return BigInt(ms) * TimeSpan.MILLISECOND.valueOf();
  }

  /** @returns the timestamp as nanoseconds since the Unix epoch. */
  override valueOf(): bigint {
    return this.value;
  }

  private toISOString(timeZone: TimeZone = "UTC"): string {
    if (timeZone === "UTC") return this.date().toISOString();
    const d = this.date();
    const offset = TimeSpan.minutes(d.getTimezoneOffset());
    return this.sub(offset).date().toISOString();
  }

  private timeString(
    milliseconds: boolean = false,
    timeZone: TimeZone = "UTC",
  ): string {
    const iso = this.toISOString(timeZone);
    return milliseconds ? iso.slice(11, 23) : iso.slice(11, 19);
  }

  private yearIn(timeZone: TimeZone): number {
    return timeZone === "UTC" ? this.year : this.localYear;
  }

  private dateString(timeZone: TimeZone, now?: CrudeTimeStamp): string {
    const date = this.date();
    const zone = timeZone === "UTC" ? "UTC" : undefined;
    const month = date.toLocaleString("default", { month: "short", timeZone: zone });
    const day = date.toLocaleString("default", { day: "numeric", timeZone: zone });
    const text = `${month} ${day}`;
    if (now == null) return text;
    const year = this.yearIn(timeZone);
    return year === new TimeStamp(now).yearIn(timeZone) ? text : `${text}, ${year}`;
  }

  /** @returns The UTC offset for the time zone of the machine. */
  static get utcOffset(): TimeSpan {
    return TimeSpan.minutes(new Date().getTimezoneOffset());
  }

  /**
   * @returns a TimeSpan representing the amount time elapsed since the other timestamp.
   */
  static since(other: CrudeTimeStamp): TimeSpan {
    return TimeStamp.now().span(other);
  }

  /** @returns A JavaScript Date object representing the TimeStamp. */
  date(): Date {
    return new Date(this.milliseconds);
  }

  /** @returns true if the two timestamps name the same instant. */
  equals(other: CrudeTimeStamp): boolean {
    return this.valueOf() === new TimeStamp(other).valueOf();
  }

  /** @returns the always-positive duration between the two timestamps. */
  span(other: CrudeTimeStamp): TimeSpan {
    return this.range(other).span;
  }

  /** @returns a valid TimeRange between the two timestamps, in either order. */
  range(other: CrudeTimeStamp): TimeRange {
    return new TimeRange(this, other).makeValid();
  }

  /** @returns a valid TimeRange starting here and spanning the given TimeSpan. */
  spanRange(other: CrudeTimeSpan): TimeRange {
    return this.range(this.add(other)).makeValid();
  }

  /** @returns True if the TimeStamp represents the unix epoch, false otherwise. */
  get isZero(): boolean {
    return this.valueOf() === 0n;
  }

  /** @returns true if the TimeStamp is TimeStamp.MAX. */
  get isMax(): boolean {
    return this.valueOf() === math.MAX_INT64;
  }

  /** @returns True if the TimeStamp is after the given TimeStamp, false otherwise. */
  after(other: CrudeTimeStamp): boolean {
    return this.valueOf() > new TimeStamp(other).valueOf();
  }

  /** @returns true if this timestamp is at or after the given one. */
  afterEq(other: CrudeTimeStamp): boolean {
    return this.valueOf() >= new TimeStamp(other).valueOf();
  }

  /** @returns True if the TimeStamp is before the given TimeStamp, false otherwise. */
  before(other: CrudeTimeStamp): boolean {
    return this.valueOf() < new TimeStamp(other).valueOf();
  }

  /** @returns true if this timestamp is at or before the given one. */
  beforeEq(other: CrudeTimeStamp): boolean {
    return this.valueOf() <= new TimeStamp(other).valueOf();
  }

  /** @returns A new TimeStamp representing the sum of the TimeStamp and TimeSpan. */
  add(span: CrudeTimeSpan): TimeStamp {
    return new TimeStamp(math.add(this.valueOf(), new TimeSpan(span).valueOf()));
  }

  /** @returns a copy with the TimeSpan subtracted. */
  sub(span: CrudeTimeSpan): TimeStamp {
    return new TimeStamp(math.sub(this.valueOf(), new TimeSpan(span).valueOf()));
  }

  /** @returns the fractional hours since the unix epoch. */
  get hours(): number {
    return Number(this.valueOf()) / Number(TimeSpan.HOUR.valueOf());
  }

  /** @returns the fractional minutes since the unix epoch. */
  get minutes(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MINUTE.valueOf());
  }

  /** @returns the fractional days since the unix epoch. */
  get days(): number {
    return Number(this.valueOf()) / Number(TimeSpan.DAY.valueOf());
  }

  /** @returns the fractional seconds since the unix epoch. */
  get seconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.SECOND.valueOf());
  }

  /** @returns the floating point number of milliseconds since the unix epoch. */
  get milliseconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MILLISECOND.valueOf());
  }

  /** @returns the floating point number of microseconds since the unix epoch. */
  get microseconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MICROSECOND.valueOf());
  }

  /**
   * @returns the nanoseconds since the unix epoch as a float64, which drops resolution
   * to a quarter of a microsecond.
   */
  get nanoseconds(): number {
    return Number(this.valueOf());
  }

  /** @returns the integer year that the timestamp corresponds to in UTC. */
  get year(): number {
    return this.date().getUTCFullYear();
  }

  /** @returns the integer year that the timestamp corresponds to in local time. */
  get localYear(): number {
    return this.date().getFullYear();
  }

  /** @returns a copy of the timestamp with the year changed in UTC. */
  setYear(year: number): TimeStamp {
    const d = this.date();
    d.setUTCFullYear(year);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the year changed in local time. */
  setLocalYear(year: number): TimeStamp {
    const d = this.date();
    d.setFullYear(year);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer month that the timestamp corresponds to within its year in
   * UTC. */
  get month(): number {
    return this.date().getUTCMonth();
  }

  /** @returns the integer month that the timestamp corresponds to within its year in
   * local time. */
  get localMonth(): number {
    return this.date().getMonth();
  }

  /** @returns a copy of the timestamp with the month changed in UTC. */
  setMonth(month: number): TimeStamp {
    const d = this.date();
    d.setUTCMonth(month);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the month changed in local time. */
  setLocalMonth(month: number): TimeStamp {
    const d = this.date();
    d.setMonth(month);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer day that the timestamp corresponds to within its month in
   * UTC. */
  get day(): number {
    return this.date().getUTCDate();
  }

  /** @returns the integer day that the timestamp corresponds to within its month in
   * local time. */
  get localDay(): number {
    return this.date().getDate();
  }

  /** @returns a copy of the timestamp with the day changed in UTC. */
  setDay(day: number): TimeStamp {
    const d = this.date();
    d.setUTCDate(day);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the day changed in local time. */
  setLocalDay(day: number): TimeStamp {
    const d = this.date();
    d.setDate(day);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer hour that the timestamp corresponds to within its day. */
  get hour(): number {
    return this.date().getUTCHours();
  }

  /** @returns the integer hour within the timestamp's day, in local time. */
  get localHour(): number {
    return this.date().getHours();
  }

  /** @returns a copy of the timestamp with the hour changed in local time. */
  setLocalHour(hour: number): TimeStamp {
    const d = this.date();
    d.setHours(hour);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the hour changed in UTC. */
  setHour(hour: number): TimeStamp {
    const d = this.date();
    d.setUTCHours(hour);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer minute that the timestamp corresponds to within its hour in
   * UTC. */
  get minute(): number {
    return this.date().getUTCMinutes();
  }

  /** @returns the integer minute that the timestamp corresponds to within its hour in
   * local time. */
  get localMinute(): number {
    return this.date().getMinutes();
  }

  /** @returns a copy of the timestamp with the minute changed in UTC. */
  setMinute(minute: number): TimeStamp {
    const d = this.date();
    d.setUTCMinutes(minute);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the minute changed in local time. */
  setLocalMinute(minute: number): TimeStamp {
    const d = this.date();
    d.setMinutes(minute);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer second within the timestamp's minute, in UTC. */
  get second(): number {
    return this.date().getUTCSeconds();
  }

  /** @returns the integer second within the timestamp's minute, in local time. */
  get localSecond(): number {
    return this.date().getSeconds();
  }

  /** @returns a copy of the timestamp with the second changed in UTC. */
  setSecond(second: number): TimeStamp {
    const d = this.date();
    d.setUTCSeconds(second);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the second changed in local time. */
  setLocalSecond(second: number): TimeStamp {
    const d = this.date();
    d.setSeconds(second);
    return this.withSubMillisecond(d);
  }

  /** @returns the integer millisecond within the timestamp's second, in UTC. */
  get millisecond(): number {
    return this.date().getUTCMilliseconds();
  }

  /** @returns the integer millisecond within the timestamp's second, in local time. */
  get localMillisecond(): number {
    return this.date().getMilliseconds();
  }

  /** @returns a copy of the timestamp with the milliseconds changed in UTC. */
  setMillisecond(millisecond: number): TimeStamp {
    const d = this.date();
    d.setUTCMilliseconds(millisecond);
    return this.withSubMillisecond(d);
  }

  /** @returns a copy of the timestamp with the milliseconds changed in local time. */
  setLocalMillisecond(millisecond: number): TimeStamp {
    const d = this.date();
    d.setMilliseconds(millisecond);
    return this.withSubMillisecond(d);
  }

  /**
   * @param now - Adds the year to "date", "dateTime", and "preciseDate" when the
   * timestamp is in another year than now.
   * @returns the timestamp formatted per format, defaulting to ISO in UTC.
   *
   * @example ts.toString("dateTime", "local", now) // => "Dec 9, 2025 10:00:00"
   */
  override toString(
    format: TimestampFormat = "ISO",
    timeZone: TimeZone = "UTC",
    now?: CrudeTimeStamp,
  ): string {
    switch (format) {
      case "ISODate":
        return this.toISOString(timeZone).slice(0, 10);
      case "time":
        return this.timeString(false, timeZone);
      case "preciseTime":
        return this.timeString(true, timeZone);
      case "date":
        return this.dateString(timeZone, now);
      case "preciseDate":
        return `${this.dateString(timeZone, now)} ${this.timeString(true, timeZone)}`;
      case "dateTime":
        return `${this.dateString(timeZone, now)} ${this.timeString(false, timeZone)}`;
      default:
        return this.toISOString(timeZone);
    }
  }

  /**
   * @returns the part of the timestamp below divisor, which must be an even unit (a
   * day, hour, minute, second, millisecond, or microsecond).
   *
   * @example TimeStamp.now().remainder(TimeSpan.DAY) // => today's time of day
   */
  remainder(divisor: CrudeTimeSpan): TimeStamp {
    return remainder(this, divisor);
  }

  /** @returns true if both timestamps fall on the same calendar day in timeZone. */
  isSameDay(other: CrudeTimeStamp, timeZone: TimeZone = "UTC"): boolean {
    return (
      this.toString("ISODate", timeZone) ===
      new TimeStamp(other).toString("ISODate", timeZone)
    );
  }

  /**
   * @returns the timestamp as `YYYY-MM-DD HH:MM:SS`, followed by the fractional second
   * in three-digit groups (`.250 137 004`) with trailing zero groups dropped. The
   * layout is fixed, and {@link TimeStamp.parse} reads it back without loss.
   */
  toPreciseString(timeZone: TimeZone = "UTC"): string {
    const second = TimeSpan.SECOND.valueOf();
    const fraction = ((this.valueOf() % second) + second) % second;
    const whole = new TimeStamp(this.valueOf() - fraction);
    const base = whole.toISOString(timeZone).slice(0, 19).replace("T", " ");
    if (fraction === 0n) return base;
    const digits = fraction.toString().padStart(9, "0");
    const groups = [digits.slice(0, 3), digits.slice(3, 6), digits.slice(6, 9)];
    while (groups[groups.length - 1] === "000") groups.pop();
    return `${base}.${groups.join(" ")}`;
  }

  /** @returns a timestamp at date that keeps this one's digits below a millisecond. */
  private withSubMillisecond(date: Date): TimeStamp {
    return new TimeStamp(date).add(
      new TimeSpan(this.valueOf() % TimeSpan.MILLISECOND.valueOf()),
    );
  }

  /** @returns a copy truncated down to a multiple of span. */
  truncate(span: CrudeTimeSpan): TimeStamp {
    return this.sub(this.remainder(span));
  }

  /**
   * @returns the format that suits the span's magnitude: "date" at 30 days and up,
   * "dateTime" at 1 day, "time" at 1 hour, and "preciseTime" below that.
   */
  formatBySpan(span: CrudeTimeSpan): TimestampFormat {
    const magnitude = new TimeSpan(span);
    if (magnitude.greaterThanOrEqual(TimeSpan.days(30))) return "date";
    if (magnitude.greaterThanOrEqual(TimeSpan.DAY)) return "dateTime";
    if (magnitude.greaterThanOrEqual(TimeSpan.HOUR)) return "time";
    return "preciseTime";
  }

  /**
   * Parses a date (`2026-08-23`), a date-time with a `T` or a space, a 24-hour or
   * `am`/`pm` time, and a fraction of up to nine digits (`2026-08-23 14:05:00.250
   * 137`), or a date-time with a zone (`Z`, `+02:00`). Reads every
   * {@link toPreciseString} back.
   * @param timeZone - the zone of a string that names none. Ignored for a string with a
   * zone.
   * @returns the timestamp, or null when the text is not an instant that exists.
   */
  static parse(text: string, timeZone: TimeZone = "UTC"): TimeStamp | null {
    const trimmed = text.trim().replace(FRACTION_GROUP_GAP_RE, "");
    if (ISO_ZONE_RE.test(trimmed)) {
      const date = DATE_RE.exec(trimmed.slice(0, 10));
      if (date == null || !dayExists(date)) return null;
      // Date reads a fraction to the millisecond only, and only a T before the time.
      const fraction = LONG_FRACTION_RE.exec(trimmed)?.[1];
      const iso = `${trimmed.slice(0, 10)}T${trimmed.slice(11)}`;
      const ms = Date.parse(
        iso.replace(LONG_FRACTION_RE, (_, f: string) => `.${f.slice(0, 3)}`),
      );
      if (Number.isNaN(ms)) return null;
      const sub = fractionToNanoseconds(fraction) % TimeSpan.MILLISECOND.valueOf();
      return new TimeStamp(new Date(ms)).add(new TimeSpan(sub));
    }
    const [datePart, ...timeParts] = trimmed.split(/[T ]/);
    const date = datePart == null ? null : DATE_RE.exec(datePart);
    if (date == null) return null;
    const year = Number(date[1]);
    const month = Number(date[2]);
    const day = Number(date[3]);
    let [hour, minute, second, fraction] = [0, 0, 0, 0n];
    if (timeParts.length > 0) {
      const time = TIME_OF_DAY_RE.exec(timeParts.join(" "));
      if (time == null) return null;
      const meridiem = time[5]?.toLowerCase();
      hour = Number(time[1]);
      if (meridiem != null) {
        if (hour < 1 || hour > 12) return null;
        hour = (hour % 12) + (meridiem === "pm" ? 12 : 0);
      }
      minute = Number(time[2]);
      second = Number(time[3] ?? 0);
      fraction = fractionToNanoseconds(time[4]);
      if (hour > 23 || minute > 59 || second > 59) return null;
    }
    const local = timeZone === "local";
    const d = local
      ? new Date(year, month - 1, day, hour, minute, second)
      : new Date(Date.UTC(year, month - 1, day, hour, minute, second));
    // Date rolls a day that does not exist into the next month, and a local time in a
    // daylight saving gap past the gap.
    const resolved = local
      ? [d.getFullYear(), d.getMonth() + 1, d.getDate(), d.getHours(), d.getMinutes()]
      : [d.getUTCFullYear(), d.getUTCMonth() + 1, d.getUTCDate(), hour, minute];
    const parsed = [year, month, day, hour, minute];
    // A date with no time is the start of its day, even when the zone skips midnight.
    const checked = timeParts.length > 0 ? parsed.length : 3;
    if (resolved.slice(0, checked).some((v, i) => v !== parsed[i])) return null;
    return new TimeStamp(d).add(new TimeSpan(fraction));
  }

  /**
   * @returns the current UTC time. The resolution is finer than a millisecond in
   * runtimes that have `Temporal`, and a millisecond in other runtimes.
   */
  static now(): TimeStamp {
    if (typeof Temporal !== "undefined")
      return new TimeStamp(Temporal.Now.instant().epochNanoseconds);
    return new TimeStamp(new Date());
  }

  /** @returns the latest of the given timestamps. */
  static max(...timestamps: CrudeTimeStamp[]): TimeStamp {
    let max = TimeStamp.MIN;
    for (const ts of timestamps) {
      const t = new TimeStamp(ts);
      if (t.after(max)) max = t;
    }
    return max;
  }

  /** @returns the earliest of the given timestamps. */
  static min(...timestamps: CrudeTimeStamp[]): TimeStamp {
    let min = TimeStamp.MAX;
    for (const ts of timestamps) {
      const t = new TimeStamp(ts);
      if (t.before(min)) min = t;
    }
    return min;
  }

  /** @returns A TimeStamp representing the given number of nanoseconds. */
  static nanoseconds(value: number): TimeStamp {
    return new TimeStamp(value);
  }

  /** @returns a new TimeStamp n microseconds after the unix epoch */
  static microseconds(value: number): TimeStamp {
    return TimeStamp.nanoseconds(value * 1000);
  }

  /** @returns a new TimeStamp n milliseconds after the unix epoch */
  static milliseconds(value: number): TimeStamp {
    return TimeStamp.microseconds(value * 1000);
  }

  /** @returns a new TimeStamp n seconds after the unix epoch */
  static seconds(value: number): TimeStamp {
    return TimeStamp.milliseconds(value * 1000);
  }

  /** @returns a new TimeStamp n minutes after the unix epoch */
  static minutes(value: number): TimeStamp {
    return TimeStamp.seconds(value * 60);
  }

  /** @returns a new TimeStamp n hours after the unix epoch */
  static hours(value: number): TimeStamp {
    return TimeStamp.minutes(value * 60);
  }

  /** @returns a new TimeStamp n days after the unix epoch */
  static days(value: number): TimeStamp {
    return TimeStamp.hours(value * 24);
  }

  /** The maximum possible value for a timestamp */
  static readonly MAX = new TimeStamp(math.MAX_INT64);

  /** The minimum possible value for a timestamp */
  static readonly MIN = new TimeStamp(0);

  /** The unix epoch */
  static readonly ZERO = new TimeStamp(0);

  /** A zod schema for validating timestamps */
  static readonly z: TimeStampZ = createTimeStampZ(TimeStamp);

  /**
   * @returns a positive number when a is after b, negative when before, 0 when equal.
   */
  static sort(this: void, a: TimeStamp, b: TimeStamp): number {
    return Number(a.valueOf() - b.valueOf());
  }
}

// The class passes itself for the same reason as in createTimeStampZ.
const createTimeSpanZ = (Class: typeof TimeSpan) =>
  z.union([
    z.object({ value: z.bigint() }).transform((v) => new TimeSpan(v.value)),
    z
      .string()
      .regex(NANOSECONDS_RE)
      .transform((n) => new TimeSpan(BigInt(n))),
    z.number().transform((n) => new TimeSpan(n)),
    z.bigint().transform((n) => new TimeSpan(n)),
    z.instanceof(Class),
    z.instanceof(TimeStamp).transform((t) => new TimeSpan(t)),
    z.custom<Rate>((r) => r instanceof Rate).transform((r) => new TimeSpan(r)),
  ]);
type TimeSpanZSchema = ReturnType<typeof createTimeSpanZ>;
/** TimeSpanZ is the type of {@link timeSpanZ}. */
export interface TimeSpanZ extends TimeSpanZSchema {}

/** TimeSpan represents a nanosecond precision duration. */
export class TimeSpan
  extends ValueExtension<bigint>
  implements primitive.Stringer, primitive.Hashable
{
  constructor(value: CrudeTimeSpan) {
    if (typeof value === "number") value = Math.trunc(value.valueOf());
    else if (typeof value === "object" && value instanceof Rate) value = value.period;
    if (isCrudeValueExtension(value, "bigint")) value = value.value;
    super(BigInt(value.valueOf()));
  }

  /**
   * Parses a run of amounts and units, such as `30s`, `2h 30min`, `1.5 hours`, or
   * `.5d`. It reads every form {@link toString} prints, plus years (365 days), months
   * (30 days), weeks, uncommon units such as `fortnight` and `shake`, SI multiples of
   * the second (`ks`, `Ms`), and long and plural names, in any case except `Ms`. It
   * also reads clock form: `1:30` is hours and minutes, `1:30:29.5` adds seconds.
   * @returns the span, or null when the text is not a unit run or a clock.
   */
  static parse(text: string): TimeSpan | null {
    let rest = text.trim();
    if (rest.length === 0) return null;
    const clock = CLOCK_RE.exec(rest);
    if (clock != null) {
      const [, hours, minutes, seconds = "0", fraction = ""] = clock;
      return TimeSpan.hours(Number(hours))
        .add(TimeSpan.minutes(Number(minutes)))
        .add(TimeSpan.seconds(Number(seconds)))
        .add(new TimeSpan(BigInt(fraction.padEnd(9, "0").slice(0, 9))));
    }
    let total = TimeSpan.ZERO;
    while (rest.length > 0) {
      const match = UNIT_RUN_RE.exec(rest);
      if (match == null) return null;
      const [whole, amount, unit] = match;
      const span =
        unit == null
          ? undefined
          : (CASED_SPAN_UNITS[unit] ?? SPAN_UNITS[unit.toLowerCase()]);
      if (span == null) return null;
      total = total.add(span.mult(Number(amount)));
      rest = rest.slice(whole.length);
    }
    return total;
  }

  /** @returns A TimeSpan representing the given number of milliseconds. */
  static fromMilliseconds(span: CrudeTimeSpan): TimeSpan {
    if (span instanceof TimeSpan) return span;
    if (span instanceof Rate) return span.period;
    if (span instanceof TimeStamp) return new TimeSpan(span);
    if (isCrudeValueExtension(span, "bigint")) span = span.value;
    if (["number", "bigint"].includes(typeof span)) return TimeSpan.milliseconds(span);
    return new TimeSpan(span);
  }

  /** @returns the span as a count of nanoseconds. */
  override valueOf(): bigint {
    return this.value;
  }

  /** @returns the bigint nanosecond value as a string for stable hashing. */
  hash(): string {
    return this.value.toString();
  }

  /** @returns True if the TimeSpan is less than the other TimeSpan, false otherwise. */
  lessThan(other: CrudeTimeSpan): boolean {
    return this.valueOf() < new TimeSpan(other).valueOf();
  }

  /**
   * @returns True if the TimeSpan is greater than the other TimeSpan, false otherwise.
   */
  greaterThan(other: CrudeTimeSpan): boolean {
    return this.valueOf() > new TimeSpan(other).valueOf();
  }

  /** @returns true if this span is at most the other one. */
  lessThanOrEqual(other: CrudeTimeSpan): boolean {
    return this.valueOf() <= new TimeSpan(other).valueOf();
  }

  /** @returns true if this span is at least the other one. */
  greaterThanOrEqual(other: CrudeTimeSpan): boolean {
    return this.valueOf() >= new TimeSpan(other).valueOf();
  }

  /** @returns the remainder of this span divided by divisor. */
  remainder(divisor: CrudeTimeSpan): TimeSpan {
    return remainder(this, divisor);
  }

  /** @returns a copy truncated down to a multiple of span. */
  truncate(span: CrudeTimeSpan): TimeSpan {
    const unit = nanosecondsOf(span);
    return new TimeSpan((this.valueOf() / unit) * unit);
  }

  /**
   * @param format - "full" prints every non-zero unit ("2d 3h 45min 12s 500ms"),
   * "semantic" prints the one or two most significant ("2d 3h"). Defaults to "full".
   * Both print a zero span as "0s".
   */
  override toString(format: TimeSpanStringFormat = "full"): string {
    if (format === "semantic") return this.toSemanticString();
    if (this.isZero) return "0s";

    const totalDays = this.truncate(TimeSpan.DAY);
    const totalHours = this.truncate(TimeSpan.HOUR);
    const totalMinutes = this.truncate(TimeSpan.MINUTE);
    const totalSeconds = this.truncate(TimeSpan.SECOND);
    const totalMilliseconds = this.truncate(TimeSpan.MILLISECOND);
    const totalMicroseconds = this.truncate(TimeSpan.MICROSECOND);
    const totalNanoseconds = this.truncate(TimeSpan.NANOSECOND);
    const days = totalDays;
    const hours = totalHours.sub(totalDays);
    const minutes = totalMinutes.sub(totalHours);
    const seconds = totalSeconds.sub(totalMinutes);
    const milliseconds = totalMilliseconds.sub(totalSeconds);
    const microseconds = totalMicroseconds.sub(totalMilliseconds);
    const nanoseconds = totalNanoseconds.sub(totalMicroseconds);

    let str = "";
    if (!days.isZero) str += `${days.days}d `;
    if (!hours.isZero) str += `${hours.hours}h `;
    if (!minutes.isZero) str += `${minutes.minutes}min `;
    if (!seconds.isZero) str += `${seconds.seconds}s `;
    if (!milliseconds.isZero) str += `${milliseconds.milliseconds}ms `;
    if (!microseconds.isZero) str += `${microseconds.microseconds}μs `;
    if (!nanoseconds.isZero) str += `${nanoseconds.nanoseconds}ns`;
    return str.trim();
  }

  private toSemanticString(): string {
    const absValue = this.valueOf() < 0n ? -this.valueOf() : this.valueOf();
    const span = new TimeSpan(absValue);
    const isNegative = this.valueOf() < 0n;

    if (span.valueOf() === 0n) return "0s";

    if (span.lessThan(TimeSpan.SECOND)) return "< 1s";

    const totalDays = span.days;
    const totalHours = span.hours;
    const totalMinutes = span.minutes;
    const totalSeconds = span.seconds;

    const days = Math.floor(totalDays);
    const hours = Math.floor(totalHours);
    const minutes = Math.floor(totalMinutes);
    const seconds = Math.floor(totalSeconds);

    const prefix = isNegative ? "-" : "";

    if (days >= 1) {
      let result = `${days}d`;
      const remainingHours = Math.floor(totalHours - days * 24);
      if (days < 2 && remainingHours > 0) result += ` ${remainingHours}h`;
      return prefix + result;
    }

    if (hours >= 1) {
      let result = `${hours}h`;
      if (hours < 3) {
        const remainingMinutes = Math.floor(totalMinutes - hours * 60);
        if (remainingMinutes > 0) result += ` ${remainingMinutes}min`;
      }
      return prefix + result;
    }

    if (minutes >= 1) {
      let result = `${minutes}min`;
      if (minutes < 5) {
        const remainingSeconds = Math.floor(totalSeconds - minutes * 60);
        if (remainingSeconds > 0) result += ` ${remainingSeconds}s`;
      }
      return prefix + result;
    }

    return `${prefix}${seconds}s`;
  }

  /** @returns a copy multiplied by the given scalar. */
  mult(value: number): TimeSpan {
    return new TimeSpan(math.mult(this.valueOf(), value));
  }

  /** @returns a copy divided by the given scalar. */
  div(value: number): TimeSpan {
    return new TimeSpan(math.div(this.valueOf(), value));
  }

  /** @returns the decimal number of days in the TimeSpan. */
  get days(): number {
    return Number(this.valueOf()) / Number(TimeSpan.DAY.valueOf());
  }

  /** @returns the decimal number of hours in the TimeSpan. */
  get hours(): number {
    return Number(this.valueOf()) / Number(TimeSpan.HOUR.valueOf());
  }

  /** @returns the decimal number of minutes in the TimeSpan. */
  get minutes(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MINUTE.valueOf());
  }

  get seconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.SECOND.valueOf());
  }

  get milliseconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MILLISECOND.valueOf());
  }

  get microseconds(): number {
    return Number(this.valueOf()) / Number(TimeSpan.MICROSECOND.valueOf());
  }

  /** @returns The number of nanoseconds in the TimeSpan. */
  get nanoseconds(): number {
    return Number(this.valueOf());
  }

  /** @returns True if the TimeSpan represents a zero duration, false otherwise. */
  get isZero(): boolean {
    return this.valueOf() === 0n;
  }

  /** @returns true if the two spans are the same length. */
  equals(other: CrudeTimeSpan): boolean {
    return this.valueOf() === new TimeSpan(other).valueOf();
  }

  /** @returns A new TimeSpan representing the sum of the two TimeSpans. */
  add(other: CrudeTimeSpan): TimeSpan {
    return new TimeSpan(this.valueOf() + new TimeSpan(other).valueOf());
  }

  /** @returns a copy with other subtracted. The result can be negative. */
  sub(other: CrudeTimeSpan): TimeSpan {
    return new TimeSpan(this.valueOf() - new TimeSpan(other).valueOf());
  }

  abs(): TimeSpan {
    const v = this.valueOf();
    return new TimeSpan(v < 0n ? -v : v);
  }

  /** @returns A TimeSpan representing the given number of nanoseconds. */
  static nanoseconds(value: numeric.Value = 1): TimeSpan {
    return new TimeSpan(value);
  }

  /** A nanosecond. */
  static readonly NANOSECOND = TimeSpan.nanoseconds(1);

  /** @returns A TimeSpan representing the given number of microseconds. */
  static microseconds(value: numeric.Value = 1): TimeSpan {
    return TimeSpan.nanoseconds(math.mult(value, 1000));
  }

  /** A microsecond. */
  static readonly MICROSECOND = TimeSpan.microseconds(1);

  /** @returns A TimeSpan representing the given number of milliseconds. */
  static milliseconds(value: numeric.Value = 1): TimeSpan {
    return TimeSpan.microseconds(math.mult(value, 1000));
  }

  /** A millisecond. */
  static readonly MILLISECOND = TimeSpan.milliseconds(1);

  /** @returns A TimeSpan representing the given number of seconds. */
  static seconds(value: numeric.Value = 1): TimeSpan {
    return TimeSpan.milliseconds(math.mult(value, 1000));
  }

  static readonly SECOND = TimeSpan.seconds(1);

  /** @returns A TimeSpan representing the given number of minutes. */
  static minutes(value: numeric.Value = 1): TimeSpan {
    return TimeSpan.seconds(math.mult(value, 60));
  }

  /** A minute. */
  static readonly MINUTE = TimeSpan.minutes(1);

  /** @returns A TimeSpan representing the given number of hours. */
  static hours(value: numeric.Value): TimeSpan {
    return TimeSpan.minutes(math.mult(value, 60));
  }

  /** Represents an hour. */
  static readonly HOUR = TimeSpan.hours(1);

  /** @returns A TimeSpan representing the given number of days. */
  static days(value: numeric.Value): TimeSpan {
    return TimeSpan.hours(math.mult(value, 24));
  }

  /** Represents a day. */
  static readonly DAY = TimeSpan.days(1);

  /** The maximum possible value for a TimeSpan. */
  static readonly MAX = new TimeSpan(math.MAX_INT64);

  static readonly ZERO = new TimeSpan(0);

  /** A zod schema for validating and transforming time spans */
  static readonly z: TimeSpanZ = createTimeSpanZ(TimeSpan);
}

const UNIT_NAMES: [TimeSpan, string[]][] = [
  [TimeSpan.days(SIMPLE_DAYS_IN_YEAR), ["y", "yr", "yrs", "year", "years"]],
  [TimeSpan.days(SIMPLE_DAYS_IN_MONTH), ["mo", "mos", "month", "months"]],
  [TimeSpan.days(7), ["w", "wk", "wks", "week", "weeks"]],
  [TimeSpan.DAY, ["d", "day", "days"]],
  [TimeSpan.HOUR, ["h", "hr", "hrs", "hour", "hours"]],
  [TimeSpan.MINUTE, ["m", "min", "mins", "minute", "minutes"]],
  [TimeSpan.SECOND, ["s", "sec", "secs", "second", "seconds"]],
  [TimeSpan.MILLISECOND, ["ms", "msec", "msecs", "millisecond", "milliseconds"]],
  [
    TimeSpan.MICROSECOND,
    // The Greek mu is the SI prefix; the micro sign is its compatibility form.
    ["μs", "µs", "us", "usec", "usecs", "microsecond", "microseconds"],
  ],
  [TimeSpan.NANOSECOND, ["ns", "nsec", "nsecs", "nanosecond", "nanoseconds"]],
  [TimeSpan.days(10 * SIMPLE_DAYS_IN_YEAR), ["decade", "decades"]],
  [TimeSpan.days(5 * SIMPLE_DAYS_IN_YEAR), ["lustrum", "lustra", "lustrums"]],
  [TimeSpan.days(4 * SIMPLE_DAYS_IN_YEAR), ["olympiad", "olympiads"]],
  [TimeSpan.days(6 * SIMPLE_DAYS_IN_MONTH), ["semester", "semesters"]],
  [TimeSpan.days(14), ["fortnight", "fortnights"]],
  [TimeSpan.days(10), ["decaday", "decadays"]],
  [TimeSpan.seconds(8640), ["deciday", "decidays"]],
  [TimeSpan.seconds(864), ["centiday", "centidays"]],
  [TimeSpan.seconds(90), ["moment", "moments"]],
  [TimeSpan.milliseconds(86400), ["milliday", "millidays"]],
  [TimeSpan.microseconds(1209600), ["microfortnight", "microfortnights"]],
  [TimeSpan.seconds(1e6), ["megasecond", "megaseconds"]],
  [TimeSpan.seconds(1000), ["ks", "kilosecond", "kiloseconds"]],
  [TimeSpan.seconds(100), ["hs", "hectosecond", "hectoseconds"]],
  [TimeSpan.seconds(10), ["das", "decasecond", "decaseconds"]],
  [TimeSpan.milliseconds(100), ["ds", "decisecond", "deciseconds"]],
  [TimeSpan.milliseconds(10), ["cs", "centisecond", "centiseconds"]],
  [TimeSpan.nanoseconds(10), ["shake", "shakes"]],
];

const SPAN_UNITS: Record<string, TimeSpan> = Object.fromEntries(
  UNIT_NAMES.flatMap(([span, names]) => names.map((name) => [name, span])),
);

// Matched in exact case, since lowercase they collide with another unit.
const CASED_SPAN_UNITS: Record<string, TimeSpan> = { Ms: TimeSpan.seconds(1e6) };

const CLOCK_RE = /^(\d+):(\d{1,2})(?::(\d{1,2})(?:\.(\d{1,9}))?)?$/;

// Longest first, so `ms` and `min` win over `m`.
const UNIT_RUN_RE = new RegExp(
  `^(\\d+(?:\\.\\d+)?|\\.\\d+)\\s*(${[
    ...Object.keys(SPAN_UNITS),
    ...Object.keys(CASED_SPAN_UNITS),
  ]
    .sort((a, b) => b.length - a.length)
    .join("|")})\\s*`,
  "i",
);

/** Rate represents a data rate in Hz. */
export class Rate
  extends ValueExtension<number>
  implements primitive.Stringer, primitive.Hashable
{
  constructor(value: CrudeRate) {
    if (isCrudeValueExtension(value, "number")) value = value.value;
    super(value.valueOf());
  }

  /** @returns the Hz value as a string for stable hashing. */
  hash(): string {
    return this.value.toString();
  }

  /** @returns a pretty string representation of the rate in the format "X Hz". */
  override toString(): string {
    return `${this.valueOf()} Hz`;
  }

  /** @returns true if the two rates have the same value in Hz. */
  equals(other: CrudeRate): boolean {
    return this.valueOf() === new Rate(other).valueOf();
  }

  /** @returns A TimeSpan representing the period of the Rate. */
  get period(): TimeSpan {
    return TimeSpan.seconds(1 / this.valueOf());
  }

  /** @returns the number of samples the duration holds at this rate. */
  sampleCount(duration: CrudeTimeSpan): number {
    return new TimeSpan(duration).seconds * this.valueOf();
  }

  /** @returns the span that holds sampleCount samples at this rate. */
  span(sampleCount: number): TimeSpan {
    return TimeSpan.seconds(sampleCount / this.valueOf());
  }

  /** @returns A Rate representing the given number of Hz. */
  static hz(value: number): Rate {
    return new Rate(value);
  }

  /** A zod schema for validating and transforming rates */
  static readonly z = z.union([
    z.number().transform((n) => new Rate(n)),
    z.instanceof(Rate),
  ]);
}

/**
 * TimeRange is a range of time marked by a start and end timestamp. A TimeRange is
 * start inclusive and end exclusive.
 * @property start - A TimeStamp representing the start of the range.
 * @property end - A Timestamp representing the end of the range.
 */
export class TimeRange implements primitive.Stringer, primitive.Hashable {
  /** @returns a stable hash composed of the start and end timestamps. */
  hash(): string {
    return `${this.start.hash()}-${this.end.hash()}`;
  }

  /**
   * The starting TimeStamp of the TimeRange. It is not guaranteed to be before or equal
   * to the ending value; call TimeRange.makeValid() to ensure it. In most cases,
   * operations should treat start as inclusive.
   */
  start: TimeStamp;

  /**
   * The ending TimeStamp of the TimeRange. It is not guaranteed to be after or equal to
   * the starting value; call TimeRange.makeValid() to ensure it. In most cases,
   * operations should treat end as exclusive.
   */
  end: TimeStamp;

  constructor(tr: CrudeTimeRange);

  constructor(start: CrudeTimeStamp, end: CrudeTimeStamp);

  /**
   * Creates a TimeRange from the given start and end TimeStamps.
   * @param start - A TimeStamp representing the start of the range.
   * @param end - A TimeStamp representing the end of the range.
   */
  constructor(start: CrudeTimeStamp | CrudeTimeRange, end?: CrudeTimeStamp) {
    if (typeof start === "object" && "start" in start) {
      this.start = new TimeStamp(start.start);
      this.end = new TimeStamp(start.end);
    } else {
      this.start = new TimeStamp(start);
      // The overloads require end when start is a timestamp.
      this.end = new TimeStamp(end as CrudeTimeStamp);
    }
  }

  /** @returns The TimeSpan occupied by the TimeRange. */
  get span(): TimeSpan {
    return new TimeSpan(this.end.valueOf() - this.start.valueOf());
  }

  /** @returns true if the start is at or before the end. */
  get isValid(): boolean {
    return this.start.valueOf() <= this.end.valueOf();
  }

  /**
   * Makes sure the TimeRange is valid i.e. the start is before the end.
   * @returns A TimeRange that is valid.
   */
  makeValid(): TimeRange {
    return this.isValid ? this : this.swap();
  }

  /** @returns True if both start and end are TimeStamp.ZERO, false otherwise. */
  get isZero(): boolean {
    return this.start.isZero && this.end.isZero;
  }

  /** @returns true if the end of the TimeRange is TimeStamp.MAX. */
  get isOpenEnded(): boolean {
    return this.end.isMax;
  }

  /** @returns the TimeRange as a numeric object with start and end properties. */
  get numeric(): NumericTimeRange {
    return { start: Number(this.start.valueOf()), end: Number(this.end.valueOf()) };
  }

  /** @returns the TimeRange as decimal strings, which keep every nanosecond. */
  get string(): StringTimeRange {
    return { start: String(this.start.valueOf()), end: String(this.end.valueOf()) };
  }

  /** @returns A TimeRange with the start and end swapped. */
  swap(): TimeRange {
    return new TimeRange(this.end, this.start);
  }

  get numericBounds(): bounds.Bounds<number> {
    return {
      lower: Number(this.start.valueOf()),
      upper: Number(this.end.valueOf()),
    };
  }

  /** @returns True if the TimeRange is equal to the given TimeRange. */
  equals(other: CrudeTimeRange, delta: CrudeTimeSpan = TimeSpan.ZERO): boolean {
    const { start, end } = toTimeRange(other);
    const max = nanosecondsOf(delta);
    let startDist = this.start.valueOf() - start.valueOf();
    let endDist = this.end.valueOf() - end.valueOf();
    if (startDist < 0n) startDist = -startDist;
    if (endDist < 0n) endDist = -endDist;
    return startDist <= max && endDist <= max;
  }

  /** @returns A string representation of the TimeRange. */
  toString(): string {
    return `${this.start.toString()} - ${this.end.toString()}`;
  }

  /** @returns A pretty string representation of the TimeRange. */
  toPrettyString(): string {
    return `${this.start.toString("preciseDate")} - ${this.span.toString()}`;
  }

  /**
   * Checks if the two time ranges overlap. The check is symmetric, and ranges that
   * only touch at a boundary do not overlap.
   * @param delta - The minimum shared span. Defaults to zero.
   * @returns True if the two TimeRanges share at least delta of time.
   */
  overlapsWith(other: CrudeTimeRange, delta: CrudeTimeSpan = TimeSpan.ZERO): boolean {
    const range = toTimeRange(other);
    const a0 = this.start.valueOf();
    const a1 = this.end.valueOf();
    const b0 = range.start.valueOf();
    const b1 = range.end.valueOf();
    const aStart = a0 <= a1 ? a0 : a1;
    const aEnd = a0 <= a1 ? a1 : a0;
    const bStart = b0 <= b1 ? b0 : b1;
    const bEnd = b0 <= b1 ? b1 : b0;
    const min = nanosecondsOf(delta);
    if (aStart === bStart && aEnd === bEnd) return aEnd - aStart >= min;
    if (bEnd === aStart || aEnd === bStart) return false;
    // The shared span stays within TimeStamp.MIN and TimeStamp.MAX.
    let start = TimeStamp.MIN.valueOf();
    if (aStart > start) start = aStart;
    if (bStart > start) start = bStart;
    let end = TimeStamp.MAX.valueOf();
    if (aEnd < end) end = aEnd;
    if (bEnd < end) end = bEnd;
    if (end < start) return false;
    return end - start >= min;
  }

  /**
   * @param other - The TimeRange or TimeStamp to check if it is contained in the
   * TimeRange.
   * @returns True if the TimeRange contains the given TimeRange or TimeStamp. A range
   * that ends at this range's end is inside it, and a timestamp at the end is not.
   */
  contains(other: CrudeTimeRange | CrudeTimeStamp): boolean {
    if (typeof other === "object" && "start" in other) {
      const { start, end } = toTimeRange(other);
      return (
        start.valueOf() >= this.start.valueOf() && end.valueOf() <= this.end.valueOf()
      );
    }
    const ts =
      other instanceof TimeStamp ? other.valueOf() : new TimeStamp(other).valueOf();
    return this.start.valueOf() <= ts && ts < this.end.valueOf();
  }

  /**
   * @param other - The TimeRange to bound by.
   * @returns A new TimeRange that is bound by the given TimeRange.
   *
   * @example
   * const range = new TimeRange(new TimeStamp(1000), new TimeStamp(2000));
   * const other = new TimeRange(new TimeStamp(1500), new TimeStamp(2500));
   * const bounded = range.boundBy(other);
   * console.log(bounded); // TimeRange(1500, 2000)
   */
  boundBy(other: CrudeTimeRange): TimeRange {
    const next = new TimeRange(this.start, this.end);
    const { start, end } = toTimeRange(other);
    if (start.after(this.start)) next.start = start;
    if (start.after(this.end)) next.end = start;
    if (end.before(this.end)) next.end = end;
    if (end.before(this.start)) next.start = end;
    return next;
  }

  /** The maximum possible time range. */
  static readonly MAX = new TimeRange(TimeStamp.MIN, TimeStamp.MAX);

  /** A time range whose start and end are both zero. */
  static readonly ZERO = new TimeRange(TimeStamp.ZERO, TimeStamp.ZERO);

  /** A zod schema for validating and transforming time ranges */
  static readonly z = z.union([
    z
      .object({ start: TimeStamp.z, end: TimeStamp.z })
      .transform((v) => new TimeRange(v.start, v.end)),
    z.instanceof(TimeRange),
  ]);

  /**
   * A zod schema that validates time ranges with bounds checking. Ensures the range is
   * valid (start <= end) and within int64 bounds.
   */
  static readonly boundedZ = TimeRange.z
    .refine(({ isValid }) => isValid, {
      error: "Time range start time must be before or equal to time range end time",
    })
    .refine(({ end }) => end.valueOf() <= math.MAX_INT64, {
      error:
        "Time range end time must be less than or equal to the maximum value of an int64",
    })
    .refine(({ start }) => start.valueOf() >= math.MIN_INT64, {
      error:
        "Time range start time must be greater than or equal to the minimum value of an int64",
    });

  /**
   * Sorts two time ranges. The range with the earlier start time is considered less
   * than the range with the later start time. If the start times are equal, the range
   * with the earlier end time is considered less than the range with the later end
   * time.
   *
   * @param a - The first time range.
   * @param b - The second time range.
   * @returns A number indicating the order of the two time ranges. This number is
   * negative if a is earlier than b, positive if a is later than b, and 0 if they are
   * equal.
   */
  static sort(this: void, a: TimeRange, b: TimeRange): number {
    return TimeStamp.sort(a.start, b.start) || TimeStamp.sort(a.end, b.end);
  }

  /**
   * Merges the given time ranges into a single time range.
   * @param ranges - The list of `CrudeTimeRange`s to merge.
   * @returns A new `TimeRange` that is the union of the given time ranges - the start
   * is the minimum of the start times and the end is the maximum of the end times.
   */
  static merge(...ranges: CrudeTimeRange[]): TimeRange {
    const valid = ranges.map((r) => new TimeRange(r).makeValid());
    return new TimeRange(
      TimeStamp.min(...valid.map((r) => r.start)),
      TimeStamp.max(...valid.map((r) => r.end)),
    );
  }
}

// Loops over cached samples call the methods that use these, so a value that is already
// specific is not built again.
const toTimeRange = (tr: CrudeTimeRange): TimeRange =>
  tr instanceof TimeRange ? tr : new TimeRange(tr);

const nanosecondsOf = (span: CrudeTimeSpan): bigint =>
  span instanceof TimeSpan ? span.valueOf() : new TimeSpan(span).valueOf();

export type CrudeTimeStamp =
  | bigint
  | TimeStamp
  | TimeSpan
  | number
  | Date
  | string
  | DateComponents
  | CrudeValueExtension<bigint>;
export type CrudeTimeSpan =
  bigint | TimeSpan | TimeStamp | number | Rate | CrudeValueExtension<bigint>;
export type CrudeRate = Rate | number | CrudeValueExtension<number>;

export interface CrudeTimeRange {
  start: CrudeTimeStamp;
  end: CrudeTimeStamp;
}

export const numericTimeRangeZ = z.object({
  start: z.number(),
  end: z.number(),
});

/**
 * A time range backed by numbers instead of TimeStamps/BigInts. Involves a loss of
 * precision, but can be useful for serialization.
 */
export interface NumericTimeRange extends z.infer<typeof numericTimeRangeZ> {}

const numericTimeSpanZSchema = z.union([
  z.number(),
  // Go marshals telem int64s as decimal strings in JSON.
  z.string().transform(Number),
  z.bigint().transform(Number),
  z.instanceof(TimeSpan).transform((ts) => ts.nanoseconds),
  // structuredClone turns a TimeSpan into a plain {value: bigint}.
  z.object({ value: z.bigint() }).transform((v) => Number(v.value)),
]);
type NumericTimeSpanZSchema = typeof numericTimeSpanZSchema;
/** NumericTimeSpanZ is the type of {@link numericTimeSpanZ}. */
export interface NumericTimeSpanZ extends NumericTimeSpanZSchema {}

/**
 * Parses a number of nanoseconds, a decimal string, a bigint, or a TimeSpan into a
 * number of nanoseconds. A span above 2^53 ns (about 104 days) rounds to the nearest
 * number.
 */
export const numericTimeSpanZ: NumericTimeSpanZ = numericTimeSpanZSchema;

/**
 * A time span backed by a number instead of a TimeSpan/BigInt. Involves a loss of
 * precision, but can be useful for serialization.
 */
export type NumericTimeSpan = z.infer<typeof numericTimeSpanZ>;

/**
 * Parses a decimal string, a number, a bigint, or a TimeStamp into a decimal string of
 * nanoseconds since the Unix epoch.
 */
export const stringTimeStampZ = z.union([
  z.string(),
  z.number().transform(String),
  z.bigint().transform(String),
  z.instanceof(TimeStamp).transform((ts) => ts.valueOf().toString()),
  // structuredClone turns a TimeStamp into a plain {value: bigint}.
  z.object({ value: z.bigint() }).transform((v) => v.value.toString()),
]);

/**
 * A timestamp backed by a decimal string instead of a TimeStamp/BigInt. Keeps int64
 * precision in plain-data document state.
 */
export type StringTimeStamp = z.infer<typeof stringTimeStampZ>;

export const stringTimeRangeZ = z.object({
  start: stringTimeStampZ,
  end: stringTimeStampZ,
});

/**
 * A time range backed by decimal strings. Keeps int64 precision in plain-data form
 * and document state.
 */
export interface StringTimeRange extends z.infer<typeof stringTimeRangeZ> {}

export const timeRangeZ = TimeRange.z;
export const timeStampZ = TimeStamp.z;
export const timeSpanZ = TimeSpan.z;
export const rateZ = Rate.z;
export const timeRangeBoundedZ = TimeRange.boundedZ;
