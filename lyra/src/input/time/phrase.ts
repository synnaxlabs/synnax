// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

// Looked up in exact case before lowercase, so `Ms` stays apart from `ms`.
const ABBREVIATIONS: Record<string, string> = {
  Ms: "megaseconds",
  ms: "milliseconds",
  s: "seconds",
  sec: "seconds",
  secs: "seconds",
  m: "minutes",
  min: "minutes",
  mins: "minutes",
  h: "hours",
  hr: "hours",
  hrs: "hours",
  d: "days",
  w: "weeks",
  wk: "weeks",
  wks: "weeks",
};

/** Spells out `5m ago` as `5 minutes ago`. */
export const expandAbbreviations = (text: string): string =>
  text.replace(
    /(\d+(?:\.\d+)?)\s*(ms|secs?|s|mins?|m|hrs?|h|d|wks?|w)\b/gi,
    (_, n: string, unit: string) =>
      `${n} ${ABBREVIATIONS[unit] ?? ABBREVIATIONS[unit.toLowerCase()]}`,
  );

const WORD_NUMBERS: Record<string, number> = {
  a: 1,
  an: 1,
  one: 1,
  two: 2,
  three: 3,
  four: 4,
  five: 5,
  six: 6,
  seven: 7,
  eight: 8,
  nine: 9,
  ten: 10,
  eleven: 11,
  twelve: 12,
  fifteen: 15,
  twenty: 20,
  thirty: 30,
  forty: 40,
  fifty: 50,
  sixty: 60,
  ninety: 90,
  half: 0.5,
  quarter: 0.25,
};

/** Rewrites `an hour and a half` or `90 mins` as `1.5 hours` or `90 minutes`. */
export const normalizeDuration = (text: string): string => {
  let t = expandAbbreviations(text).toLowerCase().trim();
  t = t.replace(
    /\b(half|quarter) (?:of )?(?:an?|one) (hour|minute|second)\b/g,
    (_, f: string, u: string) => `${WORD_NUMBERS[f]} ${u}s`,
  );
  t = t.replace(
    /\b(\w+) (hours?|minutes?|seconds?|days?) and a half\b/g,
    (_, n: string, u: string) => `${(WORD_NUMBERS[n] ?? Number(n)) + 0.5} ${u}`,
  );
  t = t.replace(
    /\b(\w+) and a half (hours?|minutes?|seconds?|days?)\b/g,
    (_, n: string, u: string) => `${(WORD_NUMBERS[n] ?? Number(n)) + 0.5} ${u}`,
  );
  t = t.replace(
    /\b(a|an|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|fifteen|twenty|thirty|forty|fifty|sixty|ninety)\b/g,
    (w: string) => String(WORD_NUMBERS[w]),
  );
  return t;
};

/** Reads a duration in words: `an hour and a half`, `2 hours, 30 minutes`. */
export const parseDuration = (text: string): TimeSpan | null =>
  TimeSpan.parse(normalizeDuration(text).replace(/\s*(?:\band\b|,)\s*/g, " "));

type CalendarUnit = "day" | "week" | "month" | "year";

/** A run of whole calendar units in local time: `[start, end)`. */
interface Days {
  start: Date;
  end: Date;
  unit: CalendarUnit;
}

const midnight = (d: Date, days: number = 0): Date =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);

const day = (d: Date): Days => ({ start: d, end: midnight(d, 1), unit: "day" });

// Weeks start on Monday.
const weekStart = (d: Date): Date => midnight(d, -((d.getDay() + 6) % 7));

const month = (year: number, index: number): Days => ({
  start: new Date(year, index, 1),
  end: new Date(year, index + 1, 1),
  unit: "month",
});

/** Moves a day by whole months, held to the last day of a shorter month. */
const addMonths = (d: Date, months: number): Date => {
  const last = new Date(d.getFullYear(), d.getMonth() + months + 1, 0).getDate();
  return new Date(d.getFullYear(), d.getMonth() + months, Math.min(d.getDate(), last));
};

const WEEKDAYS = [
  "monday",
  "tuesday",
  "wednesday",
  "thursday",
  "friday",
  "saturday",
  "sunday",
];

const MONTHS = [
  "january",
  "february",
  "march",
  "april",
  "may",
  "june",
  "july",
  "august",
  "september",
  "october",
  "november",
  "december",
];

/** Matches a full name or a prefix of at least three letters: `tue`, `sept`. */
const nameIndex = (names: string[], word: string): number =>
  word.length < 3 ? -1 : names.findIndex((name) => name.startsWith(word));

const RELATIVE_DAY: Record<string, number> = { yesterday: -1, today: 0, tomorrow: 1 };

const readRelativeDay = (text: string, today: Date): Days | null => {
  const offset = RELATIVE_DAY[text];
  return offset == null ? null : day(midnight(today, offset));
};

const WEEKDAY_RE = /^(?:(this|next|last)\s+)?([a-z]+)$/;

// `monday` and `this monday` are the next one from today on. `next` and `last` name
// the day in the week after or before this one.
const readWeekday = (text: string, today: Date): Days | null => {
  const match = WEEKDAY_RE.exec(text);
  if (match == null) return null;
  const [, which, name] = match;
  const index = nameIndex(WEEKDAYS, name);
  if (index === -1) return null;
  if (which == null || which === "this") {
    const ahead = (index - ((today.getDay() + 6) % 7) + 7) % 7;
    return day(midnight(today, ahead));
  }
  return day(midnight(weekStart(today), (which === "next" ? 7 : -7) + index));
};

const SHIFT: Record<string, number> = { last: -1, this: 0, next: 1 };
const CALENDAR_RE = /^(last|this|next)\s+(week|month|year)$/;

const readCalendar = (text: string, today: Date): Days | null => {
  const match = CALENDAR_RE.exec(text);
  if (match == null) return null;
  const shift = SHIFT[match[1]];
  const year = today.getFullYear();
  switch (match[2]) {
    case "week": {
      const start = midnight(weekStart(today), 7 * shift);
      return { start, end: midnight(start, 7), unit: "week" };
    }
    case "month":
      return month(year, today.getMonth() + shift);
    default:
      return {
        start: new Date(year + shift, 0, 1),
        end: new Date(year + shift + 1, 0, 1),
        unit: "year",
      };
  }
};

const AGO_RE = /^(.+?)\s+ago$/;
const IN_RE = /^in\s+(.+)$/;
const FROM_NOW_RE = /^(.+?)\s+from\s+now$/;
const CALENDAR_COUNT_RE = /^(\d+)\s+(days?|weeks?|months?|years?)$/;

/** A signed offset from now: `3 hours ago`, `in 2 days`, `a week from now`. */
const readOffset = (text: string): { body: string; sign: 1 | -1 } | null => {
  const ago = AGO_RE.exec(text);
  if (ago != null) return { body: ago[1], sign: -1 };
  const ahead = IN_RE.exec(text) ?? FROM_NOW_RE.exec(text);
  return ahead == null ? null : { body: ahead[1], sign: 1 };
};

// A count of days, weeks, months, or years from today names all of the day it lands
// on.
const readDaysAway = (text: string, today: Date): Days | null => {
  const offset = readOffset(text);
  if (offset == null) return null;
  const match = CALENDAR_COUNT_RE.exec(offset.body);
  if (match == null) return null;
  const n = Number(match[1]) * offset.sign;
  const unit = match[2].replace(/s$/, "");
  if (unit === "day") return day(midnight(today, n));
  if (unit === "week") return day(midnight(today, 7 * n));
  return day(addMonths(midnight(today), unit === "month" ? n : 12 * n));
};

const ISO_DATE_RE = /^(\d{4})-(\d{2})-(\d{2})$/;
const MONTH_DAY_RE = /^([a-z]+)\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?$/;
const DAY_MONTH_RE = /^(\d{1,2})(?:st|nd|rd|th)?\s+([a-z]+)\.?(?:,?\s+(\d{4}))?$/;
const MONTH_RE = /^([a-z]+)(?:,?\s+(\d{4}))?$/;

/** A date that does not exist, such as `feb 30`, reads as nothing. */
const calendarDay = (year: number, index: number, date: number): Days | null => {
  const d = new Date(year, index, date);
  return d.getMonth() === index && d.getDate() === date ? day(d) : null;
};

// A date without a year falls in the current year.
const readDate = (text: string, today: Date): Days | null => {
  const year = today.getFullYear();
  const iso = ISO_DATE_RE.exec(text);
  if (iso != null)
    return calendarDay(Number(iso[1]), Number(iso[2]) - 1, Number(iso[3]));
  const monthDay = MONTH_DAY_RE.exec(text);
  if (monthDay != null) {
    const index = nameIndex(MONTHS, monthDay[1]);
    if (index === -1) return null;
    return calendarDay(Number(monthDay[3] ?? year), index, Number(monthDay[2]));
  }
  const dayMonth = DAY_MONTH_RE.exec(text);
  if (dayMonth != null) {
    const index = nameIndex(MONTHS, dayMonth[2]);
    if (index === -1) return null;
    return calendarDay(Number(dayMonth[3] ?? year), index, Number(dayMonth[1]));
  }
  const alone = MONTH_RE.exec(text);
  if (alone == null) return null;
  const index = nameIndex(MONTHS, alone[1]);
  return index === -1 ? null : month(Number(alone[2] ?? year), index);
};

const DAY_FORMS = [readRelativeDay, readWeekday, readCalendar, readDaysAway, readDate];

const readDays = (text: string, today: Date): Days | null => {
  for (const read of DAY_FORMS) {
    const days = read(text, today);
    if (days != null) return days;
  }
  return null;
};

/** A time of day in milliseconds after midnight, and the am or pm it named. */
interface Clock {
  ms: number;
  meridiem?: string;
}

const CLOCK_RE = /^(\d{1,2})(?::(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?)?\s*(am|pm)?$/;
const HOUR_MS = 3_600_000;
const DAY_MS = 24 * HOUR_MS;

// A bare hour such as `3` is not a time; it needs a colon or am/pm.
const readClock = (text: string): Clock | null => {
  if (text === "noon") return { ms: 12 * HOUR_MS, meridiem: "pm" };
  if (text === "midnight") return { ms: 0, meridiem: "am" };
  const match = CLOCK_RE.exec(text);
  if (match == null) return null;
  const [, h, min = "0", sec = "0", frac = "", meridiem] = match;
  if (!text.includes(":") && meridiem == null) return null;
  let hour = Number(h);
  const minute = Number(min);
  const second = Number(sec);
  if (minute > 59 || second > 59) return null;
  if (meridiem != null) {
    if (hour < 1 || hour > 12) return null;
    hour = (hour % 12) + (meridiem === "pm" ? 12 : 0);
  } else if (hour > 23) return null;
  const ms = ((hour * 60 + minute) * 60 + second) * 1000 + Number(frac.padEnd(3, "0"));
  return { ms, meridiem };
};

const CLOCK_SPAN_RE = /^(.+?)\s*(?:-|\s(?:to|until|till)\s)\s*(.+)$/;

/** Times of day as offsets from midnight: one for an instant, two for a span. */
type Times = [number] | [number, number];

const readTimes = (text: string): Times | null => {
  const t = text.replace(/^(?:at|from)\s+/, "");
  const single = readClock(t);
  if (single != null) return [single.ms];
  const match = CLOCK_SPAN_RE.exec(t);
  if (match == null) return null;
  const to = readClock(match[2]);
  if (to == null) return null;
  const own = readClock(match[1]);
  // A start without am or pm, as in `9:30-10:15am` or `11-1pm`, takes the one that
  // puts it before the end.
  const flip = to.meridiem === "am" ? "pm" : "am";
  const guesses =
    own?.meridiem != null || to.meridiem == null
      ? [own]
      : [
          readClock(`${match[1]} ${to.meridiem}`),
          own,
          readClock(`${match[1]} ${flip}`),
        ];
  const from = guesses.find((c) => c != null && c.ms < to.ms) ?? own;
  if (from == null) return null;
  // A span that ends at or before its start ends the next day.
  return [from.ms, to.ms <= from.ms ? to.ms + DAY_MS : to.ms];
};

/** The time `ms` after the midnight of `d`, kept right across a clock change. */
const atTime = (d: Date, ms: number): TimeStamp => {
  const days = Math.floor(ms / DAY_MS);
  const rest = ms - days * DAY_MS;
  const hour = Math.floor(rest / HOUR_MS);
  const minute = Math.floor((rest % HOUR_MS) / 60_000);
  const second = Math.floor((rest % 60_000) / 1000);
  return new TimeStamp(
    new Date(
      d.getFullYear(),
      d.getMonth(),
      d.getDate() + days,
      hour,
      minute,
      second,
      rest % 1000,
    ),
  );
};

/** The span a phrase names. */
export interface Phrase {
  /** Zero length for an instant, such as `3h ago` or `monday 3pm`. */
  range: TimeRange;
  /** The phrase names all of a day, week, month, or year. */
  whole: boolean;
}

const onDay = (d: Date, times: Times): Phrase => {
  const start = atTime(d, times[0]);
  const end = times.length === 2 ? atTime(d, times[1]) : start;
  return { range: new TimeRange(start, end), whole: false };
};

// A time and a day in either order: `yesterday at 1pm`, `1pm on aug 17`.
const readDayAndTime = (words: string[], today: Date): Phrase | null => {
  for (let i = 1; i < words.length; i++) {
    const left = words.slice(0, i).join(" ");
    const right = words.slice(i).join(" ");
    const leading = readDays(left, today);
    const trailing = leading?.unit === "day" ? readTimes(right) : null;
    if (leading != null && trailing != null) return onDay(leading.start, trailing);
    const days = readDays(right.replace(/^on\s+/, ""), today);
    const times = days?.unit === "day" ? readTimes(left) : null;
    if (days != null && times != null) return onDay(days.start, times);
  }
  return null;
};

/**
 * Reads a phrase in local time. It reads days (`yesterday`, `last monday`, `aug 17`,
 * `2 days ago`), calendar units (`last week`, `this month`, `march 2025`), offsets
 * from now (`3h ago`, `in 2 hours`), times of day (`3pm`, `noon`), spans of times
 * (`9:30-10:15am`), and a day with a time (`tomorrow at 3pm`, `nov 17 9am-10am`). Weeks
 * start on Monday, and a date without a year falls in the current year.
 * @returns the span, or null when any word of the text is not part of one.
 */
export const parsePhrase = (text: string, now: TimeStamp): Phrase | null => {
  const t = normalizeDuration(text).replace(/\s+/g, " ");
  if (t.length === 0) return null;
  const today = now.date();
  const days = readDays(t, today);
  if (days != null)
    return {
      range: new TimeRange(new TimeStamp(days.start), new TimeStamp(days.end)),
      whole: true,
    };
  const offset = readOffset(t);
  const span = offset == null ? null : parseDuration(offset.body);
  if (offset != null && span != null) {
    const at = offset.sign === 1 ? now.add(span) : now.sub(span);
    return { range: new TimeRange(at, at), whole: false };
  }
  const times = readTimes(t);
  if (times != null) return onDay(midnight(today), times);
  return readDayAndTime(t.split(" "), today);
};
