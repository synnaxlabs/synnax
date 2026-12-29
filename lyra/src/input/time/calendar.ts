// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type TimeSpan, TimeStamp } from "@synnaxlabs/x";

/**
 * A reading of a wall clock: the milliseconds it would be since the epoch if the clock
 * ran in UTC. Every day is 24 hours long, so calendar math on it is exact.
 */
export type Wall = number;

/** An IANA name, or a fixed offset from UTC in milliseconds. */
export type Zone = string | number;

/** A stretch of the calendar. It holds its start and not its end. */
export interface Span {
  start: Wall;
  end: Wall;
}

export type CalendarUnit = "day" | "week" | "month" | "quarter" | "year";

export const MINUTE_MS = 60_000;
export const HOUR_MS = 60 * MINUTE_MS;
export const DAY_MS = 24 * HOUR_MS;

/** The local wall clock at an instant. */
export const localWall = (ts: TimeStamp): Wall => {
  const date = ts.date();
  return date.getTime() - date.getTimezoneOffset() * MINUTE_MS;
};

// Date reads a repeated time as the first one and moves a skipped time forward.
const localInstant = (wall: Wall): TimeStamp => {
  const w = new Date(wall);
  return new TimeStamp(
    new Date(
      w.getUTCFullYear(),
      w.getUTCMonth(),
      w.getUTCDate(),
      w.getUTCHours(),
      w.getUTCMinutes(),
      w.getUTCSeconds(),
      w.getUTCMilliseconds(),
    ),
  );
};

const formatOf = (zone: string): Intl.DateTimeFormat =>
  new Intl.DateTimeFormat("en-US", {
    timeZone: zone,
    hourCycle: "h23",
    year: "numeric",
    month: "numeric",
    day: "numeric",
    hour: "numeric",
    minute: "numeric",
    second: "numeric",
  });

/** The offset from UTC at `ms` in the zone of `format`, in milliseconds. */
const offsetAt = (format: Intl.DateTimeFormat, ms: number): number => {
  const parts = format.formatToParts(ms);
  const get = (type: Intl.DateTimeFormatPartTypes): number =>
    Number(parts.find((p) => p.type === type)?.value);
  const wall = Date.UTC(
    get("year"),
    get("month") - 1,
    get("day"),
    get("hour"),
    get("minute"),
    get("second"),
  );
  return wall - Math.floor(ms / 1000) * 1000;
};

// Treats a repeated time and a skipped time as localInstant does.
const instantIn = (zone: string, wall: Wall): TimeStamp => {
  const format = formatOf(zone);
  const before = offsetAt(format, wall - DAY_MS);
  const after = offsetAt(format, wall + DAY_MS);
  const isAfterChange =
    offsetAt(format, wall - before) !== before &&
    offsetAt(format, wall - after) === after;
  return new TimeStamp(new Date(wall - (isAfterChange ? after : before)));
};

/**
 * The instant when the clock of `zone`, or the local clock, shows `wall`. A repeated
 * time is the first one, and a skipped time moves forward.
 */
export const instantOf = (wall: Wall, zone?: Zone): TimeStamp => {
  if (zone == null) return localInstant(wall);
  if (typeof zone === "number") return new TimeStamp(new Date(wall - zone));
  return instantIn(zone, wall);
};

/** The clock of `zone`, or the local clock, at an instant. */
export const wallOf = (ts: TimeStamp, zone?: Zone): Wall => {
  if (zone == null) return localWall(ts);
  const ms = ts.date().getTime();
  return ms + (typeof zone === "number" ? zone : offsetAt(formatOf(zone), ms));
};

export const yearOf = (wall: Wall): number => new Date(wall).getUTCFullYear();

/** The day of the week, from 0 for Monday to 6 for Sunday. */
export const weekdayOf = (wall: Wall): number => (new Date(wall).getUTCDay() + 6) % 7;

const MONTHS_IN = { month: 1, quarter: 3, year: 12 };

/** The start of the calendar unit that holds `wall`. Weeks start on Monday. */
export const startOf = (wall: Wall, unit: CalendarUnit): Wall => {
  const day = Math.floor(wall / DAY_MS) * DAY_MS;
  if (unit === "day") return day;
  if (unit === "week") return day - weekdayOf(day) * DAY_MS;
  const date = new Date(day);
  const month = date.getUTCMonth();
  const months = MONTHS_IN[unit];
  return Date.UTC(date.getUTCFullYear(), month - (month % months));
};

/** Moves `wall` by whole months, onto the last day of a month that is too short. */
const addMonths = (wall: Wall, months: number): Wall => {
  const date = new Date(wall);
  const first = Date.UTC(date.getUTCFullYear(), date.getUTCMonth() + months);
  const last = new Date(first);
  last.setUTCMonth(last.getUTCMonth() + 1, 0);
  const day = Math.min(date.getUTCDate(), last.getUTCDate());
  return first + (day - 1) * DAY_MS + (wall - startOf(wall, "day"));
};

/** Moves `wall` by `count` of a calendar unit. */
export const add = (wall: Wall, unit: CalendarUnit, count: number): Wall => {
  if (unit === "day") return wall + count * DAY_MS;
  if (unit === "week") return wall + count * 7 * DAY_MS;
  return addMonths(wall, count * MONTHS_IN[unit]);
};

/** The calendar unit `count` units after the one that holds `wall`. */
export const spanAt = (wall: Wall, unit: CalendarUnit, count: number = 0): Span => {
  const start = add(startOf(wall, unit), unit, count);
  return { start, end: add(start, unit, 1) };
};

/** The day of a date, or null for a date that does not exist, such as February 30. */
export const dayAt = (year: number, month: number, day: number): Span | null => {
  const start = Date.UTC(year, month, day);
  if (day < 1 || new Date(start).getUTCMonth() !== month) return null;
  return { start, end: start + DAY_MS };
};

/**
 * The start of the local clock hour, minute, or second that holds `now`. The wall clock
 * cannot tell the two passes of a repeated hour apart, so this rounds the instant.
 */
export const startOfClockUnit = (now: TimeStamp, unit: TimeSpan): TimeStamp => {
  const ms = now.date().getTime();
  const size = Number(unit.milliseconds);
  const wall = localWall(now);
  return new TimeStamp(new Date(ms - (((wall % size) + size) % size)));
};
