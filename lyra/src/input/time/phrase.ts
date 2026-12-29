// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";

import {
  type Amount,
  isElapsed,
  readAmount,
  readOffset,
  shift,
  signed,
} from "@/input/time/amounts";
import {
  DAY_MS,
  instantOf,
  type Span,
  spanAt,
  startOf,
  startOfClockUnit,
  type Wall,
  wallOf,
  type Zone,
} from "@/input/time/calendar";
import {
  type DateSide,
  dateSide,
  isDay,
  movedRepeat,
  readDate,
  readMonthDays,
  readRelation,
  readThisUnit,
} from "@/input/time/dates";
import { parseTimeStamp } from "@/input/time/grammar";
import { readTime, readTimes, SEPARATORS } from "@/input/time/times";
import { type Cursor, readAll, type Token, tokenize } from "@/input/time/tokens";
import { parseZone } from "@/input/time/zones";

/** The time a phrase names. */
export interface Phrase {
  start: TimeStamp;
  /** The first instant after the time, or null when the phrase names one instant. */
  end: TimeStamp | null;
  /** The phrase names whole units, such as a day or this hour. */
  calendar: boolean;
  /** The phrase names the end of a unit, as `end of today` does. */
  closing: boolean;
}

export interface PhraseOptions {
  /**
   * Reads a time with no day, a day of the week, and a date with no year as the last
   * one that started before now. Without it, a time is today's and the others are to
   * come.
   */
  past?: boolean;
}

/** A time of day with no day. */
interface TimeSide {
  kind: "time";
  time: number;
  zone?: Zone;
}

/** Instants that no zone changes: counted from now, or typed in full. */
interface FixedSide {
  kind: "fixed";
  start: TimeStamp;
  end: TimeStamp;
  calendar?: boolean;
  closing?: boolean;
}

type Side = DateSide | TimeSide | FixedSide;

interface Context extends PhraseOptions {
  text: string;
  now: TimeStamp;
  nowWall: Wall;
  today: Wall;
}

type Reader<T> = (cursor: Cursor, ctx: Context) => T | null;

const CLOCK_UNITS: Record<string, TimeSpan> = {
  hour: TimeSpan.HOUR,
  hr: TimeSpan.HOUR,
  minute: TimeSpan.MINUTE,
  min: TimeSpan.MINUTE,
  second: TimeSpan.SECOND,
  sec: TimeSpan.SECOND,
};

// `australian central standard time` is the longest name.
const MAX_ZONE_TOKENS = 4;

const readZone = (cursor: Cursor, { text }: Context, afterTime: boolean): Zone | null =>
  cursor.attempt((c) => {
    c.word("in");
    for (let count = MAX_ZONE_TOKENS; count > 0; count--) {
      const tokens = c.peek(count);
      if (tokens.length < count) continue;
      const name = textOf(text, tokens).toLowerCase().replace(/\s+/g, " ");
      const zone = parseZone(name, afterTime);
      if (zone == null) continue;
      c.take(count);
      return zone;
    }
    return null;
  });

const textOf = (text: string, tokens: Token[]): string =>
  tokens.length === 0 ? "" : text.slice(tokens[0].from, tokens[tokens.length - 1].to);

const fixed = (start: TimeStamp, end: TimeStamp = start): FixedSide => ({
  kind: "fixed",
  start,
  end,
});

/** Reads a date, a time, or both, in either order: `yesterday 1pm`, `1pm jst`. */
const readDateTime: Reader<Side> = (cursor, ctx) => {
  let time = cursor.attempt(readTime);
  let zone = time == null ? null : readZone(cursor, ctx, true);
  const date = cursor.attempt((c) => readDate(c, ctx.today, ctx.past));
  if (date == null)
    return time == null ? null : { kind: "time", time, zone: zone ?? undefined };
  time ??= cursor.attempt(readTime);
  zone ??= readZone(cursor, ctx, time != null);
  if (time != null && !isDay(date.span)) return null;
  return { ...date, time: time ?? undefined, zone: zone ?? undefined };
};

/** Reads `this time yesterday` or `the same time last week`. */
const readSameTime: Reader<Side> = (cursor, { nowWall, today, past }) => {
  cursor.word("the");
  if (!cursor.words("this time") && !cursor.words("same time")) return null;
  const time = nowWall - today;
  const week = cursor.attempt((c) => {
    const relation = readRelation(c);
    return c.word("week") == null ? null : relation;
  });
  if (week != null) return { kind: "date", span: spanAt(today, "day", week * 7), time };
  cursor.word("on");
  const date = readDate(cursor, today, past);
  return date == null || !isDay(date.span) ? null : { ...date, time };
};

/** Reads `now`, `2 hours ago`, or `1 day 3 hours ago`. */
const readElapsed: Reader<FixedSide> = (cursor, { now, nowWall }) => {
  if (cursor.word("now") != null) return fixed(now);
  const offset = readOffset(cursor);
  if (offset == null) return null;
  const { amount, sign } = offset;
  if (amount.elapsed.isZero && !isElapsed(amount)) return null;
  const base = isElapsed(amount) ? now : instantOf(shift(nowWall, amount, sign));
  return fixed(base.add(signed(amount.elapsed, sign)));
};

/** Reads `last hour`, `this minute`, `last 3 days`, or `in the next 2 hours`. */
const readWindow: Reader<Side> = (cursor, { now, today }) => {
  cursor.word("in", "within", "over", "during");
  const relation = readRelation(cursor);
  if (relation == null) return null;
  const window = (span: TimeSpan): FixedSide =>
    relation < 0 ? fixed(now.sub(span), now) : fixed(now, now.add(span));
  const unit = cursor.lookup(CLOCK_UNITS);
  if (unit != null) {
    if (relation !== 0) return window(unit);
    const start = startOfClockUnit(now, unit);
    return { ...fixed(start, start.add(unit)), calendar: true };
  }
  const amount = relation === 0 ? null : readAmount(cursor);
  if (amount == null) return null;
  if (isElapsed(amount)) return window(amount.elapsed);
  if (!amount.elapsed.isZero) return null;
  // Whole days, without today: `last 3 days` ends at the last midnight.
  const edge = shift(today, amount, relation);
  return dateSide(
    relation < 0
      ? { start: edge, end: today }
      : { start: today + DAY_MS, end: edge + DAY_MS },
  );
};

/** Reads `start of last week`, `end of the month`, or `end of this hour`. */
const readEdge: Reader<Side> = (cursor, ctx) => {
  const edge = cursor.word("start", "beginning", "end");
  if (edge == null || cursor.word("of") == null) return null;
  const rest = cursor.take();
  // `end of the month` is the end of this one.
  const side =
    readAll(rest, [(c) => readThisUnit(c, ctx.today)]) ?? readSide(rest, ctx);
  if (side == null || side.kind === "time") return null;
  const closing = edge === "end";
  if (side.kind === "fixed") {
    if (side.start.equals(side.end)) return null;
    return { ...fixed(closing ? side.end : side.start), closing };
  }
  if (side.time != null) return null;
  const { span, repeat, zone } = side;
  const edgeOf = ({ start, end }: Span): Span => {
    const at = closing ? end : start;
    return { start: at, end: at };
  };
  return {
    kind: "date",
    span: edgeOf(span),
    repeat: repeat && movedRepeat(repeat, edgeOf),
    time: 0,
    closing,
    zone,
  };
};

/** Reads `2 hours before noon` or `3 days after monday`. */
const readShifted: Reader<Side> = (cursor, ctx) => {
  const amount = readAmount(cursor);
  const word = cursor.word("before", "after");
  if (amount == null || word == null) return null;
  const sign = word === "after" ? 1 : -1;
  let base = readSide(cursor.take(), ctx);
  if (base == null) return null;
  const { elapsed } = amount;
  // The amount can end after now, so `2 hours after monday 1pm` starts before now.
  if (base.kind === "date" && !elapsed.isZero)
    base = settle(base, ctx, ctx.now.sub(signed(elapsed, sign)));
  if (base.kind === "fixed") {
    if (!isElapsed(amount) || !base.start.equals(base.end)) return null;
    return fixed(base.start.add(signed(elapsed, sign)));
  }
  const { time, zone } = base;
  const span = base.kind === "date" ? base.span : spanAt(ctx.today, "day");
  if (time == null && (!elapsed.isZero || !isDay(span))) return null;
  const shifted = ({ start }: Span): Span => spanAt(shift(start, amount, sign), "day");
  if (elapsed.isZero) {
    const repeat = base.kind === "date" ? base.repeat : undefined;
    return {
      kind: "date",
      span: shifted(span),
      repeat: repeat && movedRepeat(repeat, shifted),
      time,
      zone,
    };
  }
  const start = instantOf(shifted(span).start + (time ?? 0), zone);
  return fixed(start.add(signed(elapsed, sign)));
};

/** Reads the exact forms of the grammar: `now - 1h`, an epoch, an ISO string. */
const readExact: Reader<FixedSide> = (cursor, { text, now }) => {
  const parsed = parseTimeStamp(textOf(text, cursor.take()), { now });
  return parsed.ok ? fixed(parsed.value) : null;
};

const SIDE_READERS: Reader<Side>[] = [
  readDateTime,
  readSameTime,
  readElapsed,
  readWindow,
  readEdge,
  readShifted,
  readExact,
];

const readSide = (tokens: Token[], ctx: Context): Side | null =>
  readAll(
    tokens,
    SIDE_READERS.map((read) => (cursor: Cursor) => read(cursor, ctx)),
  );

/** Today in `zone`, whose date can differ from the local one. */
const todayIn = (zone: Zone | undefined, { now }: Context): Wall =>
  startOf(wallOf(now, zone), "day");

/** Places a time of day on today, or on the last day that has it before now. */
const placeTime = ({ time, zone }: TimeSide, ctx: Context): DateSide => {
  const day = todayIn(zone, ctx);
  const place = (days: number): DateSide => ({
    kind: "date",
    span: spanAt(day, "day", days),
    time,
    zone,
  });
  const today = place(0);
  return ctx.past && startOfSide(today).after(ctx.now) ? place(-1) : today;
};

/** Places a date that comes again on the last one that started at `limit` or before. */
const settle = (side: DateSide, { past, now }: Context, limit = now): DateSide => {
  const { repeat, time = 0, zone } = side;
  const span = past ? repeat?.last(wallOf(limit, zone) - time) : null;
  return span == null ? side : { ...side, span };
};

const place = (side: Side, ctx: Context): DateSide | FixedSide => {
  if (side.kind === "fixed") return side;
  return side.kind === "time" ? placeTime(side, ctx) : settle(side, ctx);
};

const startOfSide = (side: DateSide | FixedSide): TimeStamp =>
  side.kind === "fixed"
    ? side.start
    : instantOf(side.span.start + (side.time ?? 0), side.zone);

const endOfSide = (side: DateSide | FixedSide): TimeStamp => {
  if (side.kind === "fixed") return side.end;
  return side.time == null ? instantOf(side.span.end, side.zone) : startOfSide(side);
};

const isCalendar = (side: DateSide | FixedSide): boolean =>
  side.kind === "fixed" ? side.calendar === true : side.time == null;

const single = (side: Side, ctx: Context): Phrase => {
  const placed = place(side, ctx);
  const start = startOfSide(placed);
  const end = endOfSide(placed);
  return {
    start,
    end: end.equals(start) ? null : end,
    calendar: isCalendar(placed),
    closing: placed.closing === true,
  };
};

const range = (start: TimeStamp, end: TimeStamp, calendar: boolean): Phrase | null =>
  end.after(start) ? { start, end, calendar, closing: false } : null;

/** Joins two times of `day`. One that ends before it starts crosses midnight. */
const onDay = (
  day: Wall,
  [from, to]: [number, number],
  zone: Zone | undefined,
  isEnd: boolean,
): Phrase | null => {
  let [start, end] = [day + from, day + to];
  if (end <= start)
    if (isEnd) start -= DAY_MS;
    else end += DAY_MS;

  return range(instantOf(start, zone), instantOf(end, zone), false);
};

const onDate = (
  date: DateSide,
  times: [number, number],
  zone: Zone | undefined,
  isEnd: boolean,
  ctx: Context,
): Phrase | null => {
  const [from, to] = times;
  const time = isEnd && to <= from ? from - DAY_MS : from;
  return onDay(settle({ ...date, time, zone }, ctx).span.start, times, zone, isEnd);
};

const joinTimes = (
  times: [number, number],
  zone: Zone | undefined,
  ctx: Context,
): Phrase | null => {
  const today = todayIn(zone, ctx);
  const phrase = onDay(today, times, zone, false);
  if (!ctx.past || phrase == null || phrase.start.beforeEq(ctx.now)) return phrase;
  return onDay(today - DAY_MS, times, zone, false);
};

/** Makes a range of two sides. A side with no day, week, or year takes the other's. */
const join = (from: Side, to: Side, ctx: Context): Phrase | null => {
  if (from.kind !== "fixed" && to.kind !== "fixed") {
    const zone = from.zone ?? to.zone;
    from = { ...from, zone };
    to = { ...to, zone: to.zone ?? zone };
    if (from.kind === "time" && to.kind === "time" && from.zone === to.zone)
      return joinTimes([from.time, to.time], zone, ctx);
  }
  if (from.kind === "time") {
    if (to.kind === "date") {
      if (to.time == null) return null;
      return onDate(to, [from.time, to.time], from.zone, true, ctx);
    }
    from = placeTime(from, { ...ctx, past: true });
  }
  if (to.kind === "time") {
    if (from.kind === "date") {
      if (from.time == null) return null;
      return onDate(from, [from.time, to.time], from.zone, false, ctx);
    }
    to = placeTime(to, { ...ctx, past: false });
  }
  if (from.kind === "date" && from.repeat != null)
    if (to.kind === "date" && to.repeat != null) from = settle(from, ctx);
    else {
      const end = startOfSide(to);
      const limit = ctx.past && end.after(ctx.now) ? ctx.now : end;
      const span = from.repeat.last(wallOf(limit, from.zone) - (from.time ?? 0));
      if (span == null) return null;
      from = { ...from, span };
    }
  if (to.kind === "date" && to.repeat != null) {
    const start = from.kind === "fixed" ? wallOf(from.start) : from.span.start;
    const span = to.repeat.next(startOf(start, "day"));
    if (span == null) return null;
    to = { ...to, span };
  }
  const calendar = isCalendar(from) && isCalendar(to);
  return range(startOfSide(from), endOfSide(to), calendar);
};

type PhraseReader = (tokens: Token[], ctx: Context) => Phrase | null;

/** Reads `since 8am`, `since monday`: a start until now. */
const readSince: PhraseReader = (tokens, ctx) => {
  const [first, ...rest] = tokens;
  if (first.kind !== "word" || first.text !== "since") return null;
  const side = readSide(rest, ctx);
  return side == null ? null : join(side, fixed(ctx.now), ctx);
};

/** Reads a start and a length: `2h ago for 1h`, `yesterday 1pm for 30m`. */
const readFor: PhraseReader = (tokens, ctx) => {
  const at = tokens.findIndex((token) => token.kind === "word" && token.text === "for");
  if (at < 1) return null;
  const side = readSide(tokens.slice(0, at), ctx);
  if (side == null) return null;
  const length = tokens.slice(at + 1);
  const amount = readAll(length, [readAmount]) ?? clockAmount(textOf(ctx.text, length));
  if (amount == null) return null;
  const placed = place(side, ctx);
  const start = startOfSide(placed);
  let end = start;
  if (!isElapsed(amount)) {
    const { wall, zone } =
      placed.kind === "date"
        ? { wall: placed.span.start + (placed.time ?? 0), zone: placed.zone }
        : { wall: wallOf(start), zone: undefined };
    end = instantOf(shift(wall, amount, 1), zone);
  }
  const calendar = isCalendar(placed) && amount.elapsed.isZero;
  return range(start, end.add(amount.elapsed), calendar);
};

const clockAmount = (text: string): Amount | null => {
  const elapsed = TimeSpan.parse(text);
  return elapsed == null ? null : { years: 0, months: 0, days: 0, elapsed };
};

/** Reads two times of one day: `yesterday from 1pm to 2pm`, `1-2pm jst yesterday`. */
const readDayTimes: PhraseReader = (tokens, ctx) =>
  readAll(tokens, [
    (cursor) => {
      let day = cursor.attempt((c) => readDate(c, ctx.today, ctx.past));
      const isEnd = day == null;
      const times = readTimes(cursor);
      if (times == null) return null;
      let zone = readZone(cursor, ctx, true) ?? undefined;
      day ??= cursor.attempt((c) => readDate(c, ctx.today, ctx.past));
      zone ??= readZone(cursor, ctx, true) ?? undefined;
      if (day == null) return joinTimes(times, zone, ctx);
      return isDay(day.span) ? onDate(day, times, zone, isEnd, ctx) : null;
    },
  ]);

/** Reads two days of one month: `aug 17-19`. */
const readDays: PhraseReader = (tokens, ctx) => {
  const side = readAll(tokens, [(cursor) => readMonthDays(cursor, ctx.today)]);
  return side == null ? null : single(side, ctx);
};

/** Reads two ends: `3h ago to 1h ago`, `monday 3pm to tuesday 4pm`. */
const readEnds: PhraseReader = (tokens, ctx) => {
  const [first] = tokens;
  const opening = first.kind === "word" ? first.text : null;
  const separators = opening === "between" ? ["and"] : SEPARATORS;
  const body = opening === "between" || opening === "from" ? tokens.slice(1) : tokens;
  // An end can hold a separator, as `now - 1h to now` does, so each one is tried.
  for (const [i, token] of body.entries()) {
    if (!("text" in token) || !separators.includes(token.text)) continue;
    const from = readSide(body.slice(0, i), ctx);
    const to = from == null ? null : readSide(body.slice(i + 1), ctx);
    const phrase = from == null || to == null ? null : join(from, to, ctx);
    if (phrase != null) return phrase;
  }
  return null;
};

const readSingle: PhraseReader = (tokens, ctx) => {
  const side = readSide(tokens, ctx);
  return side == null ? null : single(side, ctx);
};

const PHRASE_READERS: PhraseReader[] = [
  readSingle,
  readSince,
  readFor,
  readDayTimes,
  readDays,
  readEnds,
];

/**
 * Reads a phrase that names one time or one range of time, such as `yesterday 1pm`,
 * `last week`, or `yesterday from 1pm to 2pm`. Days count from the local date of `now`,
 * and times are local unless the phrase names a zone. A time in a zone with no day
 * counts from the date in that zone.
 * @returns the time, or null when any part of the text is not understood.
 */
export const parsePhrase = (
  text: string,
  now: TimeStamp,
  options: PhraseOptions = {},
): Phrase | null => {
  const tokens = tokenize(text);
  if (tokens.length === 0) return null;
  const nowWall = wallOf(now);
  const ctx: Context = {
    ...options,
    text,
    now,
    nowWall,
    today: startOf(nowWall, "day"),
  };
  for (const read of PHRASE_READERS) {
    const phrase = read(tokens, ctx);
    if (phrase != null) return phrase;
  }
  return null;
};
