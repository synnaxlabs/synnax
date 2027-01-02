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
  HOUR_MS,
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

interface Steps {
  /** The first one that starts at `wall` or later. */
  next: (wall: Wall) => Span | null;
  /** The last one that starts at `wall` or earlier. */
  last: (wall: Wall) => Span | null;
}

/**
 * A date that comes again: a day of the week, or a date with no year. A step gives null
 * when the date it lands on does not fit.
 */
interface Repeat extends Steps {
  /** Applies `move` to every date. The moved dates must stay in order. */
  moved: (move: (span: Span) => Span) => Repeat;
  /** Keeps the dates that fit, checked before any move. */
  only: (fits: (span: Span) => boolean) => Repeat;
}

const createRepeat = (
  steps: Steps,
  move: (span: Span) => Span = (span) => span,
  fits: (span: Span) => boolean = () => true,
): Repeat => {
  const later = (span: Span): Span | null => steps.next(span.start + 1);
  const earlier = (span: Span): Span | null => steps.last(span.start - 1);
  // Months differ in length, so the size of one move only finds a place to start.
  const near = (wall: Wall): Span | null => {
    const span = steps.next(wall) ?? steps.last(wall);
    return span && steps.last(wall - (move(span).start - span.start));
  };
  const place = (span: Span | null): Span | null =>
    span != null && fits(span) ? move(span) : null;
  return {
    next: (wall) => {
      let span = near(wall);
      while (span != null && move(span).start >= wall) span = earlier(span);
      while (span != null && move(span).start < wall) span = later(span);
      return place(span);
    },
    last: (wall) => {
      let span = near(wall);
      while (span != null && move(span).start <= wall) span = later(span);
      while (span != null && move(span).start > wall) span = earlier(span);
      return place(span);
    },
    moved: (next) => createRepeat(steps, (span) => next(move(span)), fits),
    only: (check) => createRepeat(steps, move, (span) => fits(span) && check(span)),
  };
};

/** All of `span`, or one `time` on its first day. */
export interface DateSide {
  kind: "date";
  span: Span;
  time?: number;
  repeat?: Repeat;
  closing?: boolean;
  zone?: Zone;
}

/** With `past`, a weekday and a date can fit in the last year with that date. */
type DateReader = (cursor: Cursor, today: Wall, past?: boolean) => DateSide | null;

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
  quarter: "quarter",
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

const weekday = (day: number): Steps => {
  const next = (wall: Wall): Span => {
    const from = startOf(wall + DAY_MS - 1, "day");
    return spanAt(from + ((day - weekdayOf(from) + 7) % 7) * DAY_MS, "day");
  };
  return { next, last: (wall) => next(wall - 7 * DAY_MS + 1) };
};

// February 29 comes again within eight years.
const LONGEST_REPEAT_YEARS = 8;

const yearly = (at: (year: number) => Span | null): Steps => ({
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
  return dateSide(repeat.next(startOf(today, "month")), createRepeat(repeat));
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

const PARTS_OF_UNIT: Record<string, "day" | "week"> = { day: "day", week: "week" };

const PLACES: Record<string, number> = { first: 0, second: 1, third: 2, fourth: 3 };

/** Reads `second` or `2nd`, from 0, or -1 for `last`. A fifth one can be missing. */
const readPlace = (cursor: Cursor): number | null => {
  if (cursor.word("last") != null) return -1;
  const place = cursor.ordinal(1, 4);
  return place == null ? cursor.lookup(PLACES) : place - 1;
};

/** The day, weekday, or seven days at `place` in a unit, or null when it has none. */
const partOfUnit = (
  unit: Span,
  place: number,
  part: "day" | "week" | Steps,
): Span | null => {
  let start: Wall;
  if (typeof part !== "string") {
    const first = place < 0 ? part.last(unit.end - DAY_MS) : part.next(unit.start);
    if (first == null) return null;
    start = first.start + Math.max(place, 0) * 7 * DAY_MS;
  } else {
    const size = part === "day" ? DAY_MS : 7 * DAY_MS;
    start = place < 0 ? unit.end - size : unit.start + place * size;
  }
  const end = start + (part === "week" ? 7 * DAY_MS : DAY_MS);
  return start < unit.start || end > unit.end ? null : { start, end };
};

/**
 * Reads `the second tuesday of march`, `last day of last month`, or `first week of
 * june`. The first week is days 1 to 7, and the last week is the last seven days.
 */
const readPartOfUnit: DateReader = (cursor, today) => {
  cursor.word("the");
  const place = readPlace(cursor);
  if (place == null) return null;
  const day = cursor.lookup(WEEKDAYS);
  const part = day == null ? cursor.lookup(PARTS_OF_UNIT) : weekday(day);
  if (part == null || cursor.word("of") == null) return null;
  const month = cursor.lookup(MONTHS);
  if (month == null) {
    const unit =
      cursor.attempt((c) => readRelative(c, today)) ?? readThisUnit(cursor, today);
    return unit == null ? null : dateSide(partOfUnit(unit.span, place, part));
  }
  const at = (year: number): Span | null =>
    partOfUnit(spanAt(Date.UTC(year, month), "month"), place, part);
  const year = readDateYear(cursor, today);
  return year == null ? upcoming(at, today) : dateSide(at(year));
};

/** Reads `q1`, `q1 2026`, or `q1 last year`. The span of `q1` is in this year. */
const readQuarter: DateReader = (cursor, today) => {
  if (cursor.word("q") == null) return null;
  const quarter = cursor.integer(1, 4);
  if (quarter == null) return null;
  const at = (year: number): Span =>
    spanAt(Date.UTC(year, (quarter - 1) * 3), "quarter");
  const year = readDateYear(cursor, today);
  if (year != null) return dateSide(at(year));
  return dateSide(at(yearOf(today)), createRepeat(yearly(at)));
};

/** Reads `last weekend` as the Saturday and Sunday of last week. */
const readWeekend: DateReader = (cursor, today) => {
  const relation = readRelation(cursor);
  if (relation == null || cursor.word("weekend") == null) return null;
  const { end } = spanAt(today, "week", relation);
  return dateSide({ start: end - 2 * DAY_MS, end });
};

/** Reads `the week of aug 17`, the week that holds the day. */
const readWeekOf: DateReader = (cursor, today) => {
  cursor.word("the");
  if (!cursor.words("week of")) return null;
  const date = readMonthDate(cursor, today) ?? readDigits(cursor, today);
  if (date == null || !isDay(date.span)) return null;
  const weekOf = (day: Span): Span => spanAt(day.start, "week");
  return dateSide(weekOf(date.span), date.repeat?.moved(weekOf));
};

// Holidays with one date everywhere. Easter, Thanksgiving, and the like move by region.
const HOLIDAYS: [phrase: string, month: number, day: number][] = [
  ["christmas eve", 11, 24],
  ["christmas day", 11, 25],
  ["christmas", 11, 25],
  ["halloween", 9, 31],
  ["new year's day", 0, 1],
  ["new years day", 0, 1],
  ["new year's eve", 11, 31],
  ["new years eve", 11, 31],
];

const readHoliday: DateReader = (cursor, today) => {
  const holiday = HOLIDAYS.find(([phrase]) => cursor.words(phrase));
  if (holiday == null) return null;
  const [, month, day] = holiday;
  const at = (year: number): Span | null => dayAt(year, month, day);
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
const readWeekday: DateReader = (cursor, today, past) => {
  const week = cursor.attempt((c) => readWeek(c, today));
  if (week != null) {
    cursor.word("on");
    const day = cursor.lookup(WEEKDAYS);
    return day == null ? null : dateSide(weekday(day).next(week.start));
  }
  const day = cursor.lookup(WEEKDAYS);
  if (day != null) {
    const date = cursor.attempt((c) => readMonthDate(c, today));
    if (date != null) {
      const fits = (span: Span): boolean =>
        isDay(span) && weekdayOf(span.start) === day;
      const repeat = date.repeat?.only(fits);
      if (fits(date.span)) return dateSide(date.span, repeat);
      return dateSide((past && repeat?.last(today)) || null, repeat);
    }
    const of = cursor.attempt((c) => {
      c.word("of");
      return readWeek(c, today);
    });
    const repeat = weekday(day);
    return of == null
      ? dateSide(repeat.next(today), createRepeat(repeat))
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

/** Reads `the month` or `month`, the one that holds today. */
export const readThisUnit: DateReader = (cursor, today) => {
  cursor.word("the");
  const unit = cursor.lookup(CALENDAR_UNITS);
  return unit == null ? null : dateSide(spanAt(today, unit));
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
  // Before the readers that would stop at the `last week` of `last week of june`.
  readPartOfUnit,
  readQuarter,
  readWeekend,
  readWeekOf,
  readHoliday,
  readNamedDay,
  readWeekday,
  readMonthDate,
  readRelative,
  readDigits,
  readOffsetDay,
  readWide,
];

// Hours from the start of the day. A night holds the evening and the hours after it.
const PARTS_OF_DAY = {
  morning: [6, 12],
  afternoon: [12, 18],
  evening: [18, 24],
  night: [18, 30],
} satisfies Record<string, [from: number, to: number]>;

const partOfDay = (day: Span, [from, to]: [number, number]): Span => ({
  start: day.start + from * HOUR_MS,
  end: day.start + to * HOUR_MS,
});

/** Reads `tonight`, `last night`, or `this morning`. */
const readPartOfToday: DateReader = (cursor, today) => {
  const { night, ...parts } = PARTS_OF_DAY;
  const day = spanAt(today, "day");
  if (cursor.word("tonight") != null) return dateSide(partOfDay(day, night));
  if (cursor.words("last night"))
    return dateSide(partOfDay(spanAt(today, "day", -1), night));
  if (cursor.word("this") == null) return null;
  const part = cursor.lookup(parts);
  return part == null ? null : dateSide(partOfDay(day, part));
};

/** Reads the part of the day after a date, as in `yesterday morning`. */
const withPart = (cursor: Cursor, date: DateSide): DateSide => {
  const part = isDay(date.span) ? cursor.lookup(PARTS_OF_DAY) : null;
  if (part == null) return date;
  const { repeat } = date;
  const cut = (day: Span): Span => partOfDay(day, part);
  return {
    ...date,
    span: cut(date.span),
    repeat: repeat?.moved(cut),
  };
};

/** Reads a date on the calendar, counted from `today` when it is relative. */
export const readDate: DateReader = (cursor, today, past) => {
  const part = cursor.attempt((c) => readPartOfToday(c, today));
  if (part != null) return part;
  cursor.word("on");
  for (const read of DATE_READERS) {
    const date = cursor.attempt((c) => read(c, today, past));
    if (date != null) return withPart(cursor, date);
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
