// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { isElapsed, readOffset, shift } from "@/input/time/amounts";
import {
  type CalendarUnit,
  DAY_MS,
  dayAt,
  type Span,
  spanAt,
  startOf,
  type Wall,
  weekdayOf,
  yearOf,
  type Zone,
} from "@/input/time/calendar";
import { readPair } from "@/input/time/times";
import type { Cursor } from "@/input/time/tokens";

/** A date that comes again: a day of the week, or a date with no year. */
interface Repeat {
  /** The first one that starts at `wall` or later. */
  next: (wall: Wall) => Span | null;
  /** The last one that starts at `wall` or earlier. */
  last: (wall: Wall) => Span | null;
}

/** All of `span`, or one `time` on its first day. */
export interface DateSide {
  kind: "date";
  span: Span;
  time?: number;
  repeat?: Repeat;
  closing?: boolean;
  zone?: Zone;
}

type DateReader = (cursor: Cursor, today: Wall) => DateSide | null;

export const dateSide = (span: Span | null, repeat?: Repeat): DateSide | null =>
  span == null ? null : { kind: "date", span, repeat };

/** @returns whether the span is one day. */
export const isDay = ({ start, end }: Span): boolean => end - start === DAY_MS;

const MONTHS: Record<string, number> = Object.fromEntries(
  [
    "jan january",
    "feb february",
    "mar march",
    "apr april",
    "may",
    "jun june",
    "jul july",
    "aug august",
    "sep sept september",
    "oct october",
    "nov november",
    "dec december",
  ].flatMap((names, month) => names.split(" ").map((name) => [name, month])),
);

const WEEKDAYS: Record<string, number> = Object.fromEntries(
  [
    "mon monday",
    "tue tues tuesday",
    "wed weds wednesday",
    "thu thur thurs thursday",
    "fri friday",
    "sat saturday",
    "sun sunday",
  ].flatMap((names, day) => names.split(" ").map((name) => [name, day])),
);

const CALENDAR_UNITS: Record<string, CalendarUnit> = {
  day: "day",
  week: "week",
  month: "month",
  year: "year",
};

/** Where a unit sits from now: -1 for the last one, 0 for this one, 1 for the next. */
const RELATIONS: Record<string, number> = {
  last: -1,
  past: -1,
  previous: -1,
  this: 0,
  current: 0,
  next: 1,
};

export const readRelation = (cursor: Cursor): number | null => {
  cursor.word("the");
  if (cursor.words("this past")) return -1;
  return cursor.lookup(RELATIONS);
};

const weekday = (day: number): Repeat => {
  const next = (wall: Wall): Span => {
    const from = startOf(wall + DAY_MS - 1, "day");
    return spanAt(from + ((day - weekdayOf(from) + 7) % 7) * DAY_MS, "day");
  };
  return { next, last: (wall) => next(wall - 7 * DAY_MS + 1) };
};

// February 29 comes again within eight years.
const LONGEST_REPEAT_YEARS = 8;

const yearly = (at: (year: number) => Span | null): Repeat => ({
  next: (wall) => {
    const year = yearOf(wall);
    for (let i = 0; i <= LONGEST_REPEAT_YEARS; i++) {
      const span = at(year + i);
      if (span != null && span.start >= wall) return span;
    }
    return null;
  },
  last: (wall) => {
    const year = yearOf(wall);
    for (let i = 0; i <= LONGEST_REPEAT_YEARS; i++) {
      const span = at(year - i);
      if (span != null && span.start <= wall) return span;
    }
    return null;
  },
});

// A date with no year is in this month or a later one, so `aug 17` on August 19 is two
// days ago.
const upcoming = (at: (year: number) => Span | null, today: Wall) => {
  const repeat = yearly(at);
  return dateSide(repeat.next(startOf(today, "month")), repeat);
};

const readDayNumber = (cursor: Cursor): number | null =>
  cursor.integer(1, 31) ?? cursor.ordinal(1, 31);

const readYear = (cursor: Cursor): number | null => cursor.integer(1900, 2199);

/** Reads `2025` or `last year` after a date. */
const readDateYear: (cursor: Cursor, today: Wall) => number | null = (cursor, today) =>
  readYear(cursor) ??
  cursor.attempt((c) => {
    c.word("of");
    const relation = readRelation(c);
    if (relation == null || c.word("year") == null) return null;
    return yearOf(today) + relation;
  });

/** Reads `aug`, `aug 17`, `the 17th of august`, or `aug 2025`. */
const readMonthDate: DateReader = (cursor, today) => {
  cursor.word("the");
  let day = readDayNumber(cursor);
  if (day != null) cursor.word("of");
  const month = cursor.lookup(MONTHS);
  if (month == null) return null;
  day ??= cursor.attempt((c) => {
    c.word("the");
    return readDayNumber(c);
  });
  const at = (year: number): Span | null =>
    day == null ? spanAt(Date.UTC(year, month), "month") : dayAt(year, month, day);
  const year = readDateYear(cursor, today);
  return year == null ? upcoming(at, today) : dateSide(at(year));
};

const readNamedDay: DateReader = (cursor, today) => {
  const named = cursor.lookup({ today: 0, yesterday: -1, tomorrow: 1 });
  if (named != null) return dateSide(spanAt(today, "day", named));
  cursor.word("the");
  if (cursor.words("day before yesterday")) return dateSide(spanAt(today, "day", -2));
  if (cursor.words("day after tomorrow")) return dateSide(spanAt(today, "day", 2));
  return null;
};

const readWeek: (cursor: Cursor, today: Wall) => Span | null = (cursor, today) => {
  const relation = readRelation(cursor);
  if (relation == null || cursor.word("week") == null) return null;
  return spanAt(today, "week", relation);
};

/** Reads `monday`, `last friday`, `monday aug 17`, or `friday of last week`. */
const readWeekday: DateReader = (cursor, today) => {
  const week = cursor.attempt((c) => readWeek(c, today));
  if (week != null) {
    cursor.word("on");
    const day = cursor.lookup(WEEKDAYS);
    return day == null ? null : dateSide(weekday(day).next(week.start));
  }
  const day = cursor.lookup(WEEKDAYS);
  if (day != null) {
    const date = cursor.attempt((c) => readMonthDate(c, today));
    if (date != null)
      return isDay(date.span) && weekdayOf(date.span.start) === day ? date : null;
    const of = cursor.attempt((c) => {
      c.word("of");
      return readWeek(c, today);
    });
    const repeat = weekday(day);
    return of == null
      ? dateSide(repeat.next(today), repeat)
      : dateSide(repeat.next(of.start));
  }
  cursor.word("the");
  const isPast = cursor.words("this past") || cursor.word("past") != null;
  const relation = isPast ? 0 : readRelation(cursor);
  const named = cursor.lookup(WEEKDAYS);
  if (relation == null || named == null) return null;
  const repeat = weekday(named);
  if (isPast) return dateSide(repeat.last(today - DAY_MS));
  // `last friday` is the Friday of last week and `next friday` the one of next week.
  if (relation === 0) return dateSide(repeat.next(today));
  return dateSide(repeat.next(spanAt(today, "week", relation).start));
};

/** Reads `last week`, `this month`, `last june`, or `the 5th of next month`. */
const readRelative: DateReader = (cursor, today) => {
  const day = cursor.attempt((c) => {
    c.word("the");
    const found = readDayNumber(c);
    return found != null && c.word("of") != null ? found : null;
  });
  const relation = readRelation(cursor);
  if (relation == null) return null;
  const month = day == null ? cursor.lookup(MONTHS) : null;
  if (month != null) {
    const { next, last } = yearly((year) => spanAt(Date.UTC(year, month), "month"));
    if (relation === 0) return dateSide(next(startOf(today, "year")));
    // `last june` ends before this month, and `next june` starts after it.
    const current = startOf(today, "month");
    return dateSide(relation < 0 ? last(current - 1) : next(current + 1));
  }
  const unit = cursor.lookup(CALENDAR_UNITS);
  if (unit == null) return null;
  const span = spanAt(today, unit, relation);
  if (day == null) return dateSide(span);
  if (unit !== "month") return null;
  const start = new Date(span.start);
  return dateSide(dayAt(start.getUTCFullYear(), start.getUTCMonth(), day));
};

const readDigits: DateReader = (cursor) => {
  const date = cursor.token("date");
  return date == null ? null : dateSide(dayAt(date.year, date.month, date.day));
};

/** Reads `2025`, `in 2025`, or `in june`. */
const readWide: DateReader = (cursor, today) => {
  const isIn = cursor.word("in") != null;
  const year = readYear(cursor);
  if (year != null) return dateSide(spanAt(Date.UTC(year, 0), "year"));
  const month = isIn ? readMonthDate(cursor, today) : null;
  return month == null || isDay(month.span) ? null : month;
};

/** Reads `3 days ago`, which names a day. */
const readOffsetDay: DateReader = (cursor, today) => {
  const offset = readOffset(cursor);
  if (offset == null || isElapsed(offset.amount)) return null;
  if (!offset.amount.elapsed.isZero) return null;
  return dateSide(spanAt(shift(today, offset.amount, offset.sign), "day"));
};

const DATE_READERS: DateReader[] = [
  readNamedDay,
  readWeekday,
  readMonthDate,
  readRelative,
  readDigits,
  readOffsetDay,
  readWide,
];

/** Reads a date on the calendar, counted from `today` when it is relative. */
export const readDate: DateReader = (cursor, today) => {
  cursor.word("on");
  for (const read of DATE_READERS) {
    const date = cursor.attempt((c) => read(c, today));
    if (date != null) return date;
  }
  return null;
};

/** Reads two days of one month: `aug 17-19`, `17 to 19 august 2025`. */
export const readMonthDays: DateReader = (cursor, today) => {
  let month = cursor.lookup(MONTHS);
  const days = readPair(cursor, readDayNumber);
  cursor.word("of");
  month ??= cursor.lookup(MONTHS);
  if (days == null || month == null) return null;
  const [first, last] = days;
  const year = readDateYear(cursor, today);
  const at = (y: number): Span | null => {
    const [from, to] = [dayAt(y, month, first), dayAt(y, month, last)];
    if (from == null || to == null || to.start <= from.start) return null;
    return { start: from.start, end: to.end };
  };
  return year == null ? upcoming(at, today) : dateSide(at(year));
};
