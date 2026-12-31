// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";

import { add, type Wall } from "@/input/time/calendar";
import { type Cursor, readAll, tokenize } from "@/input/time/tokens";

/** An amount of time. Days and longer move on the calendar, and the rest elapses. */
export interface Amount {
  years: number;
  months: number;
  days: number;
  elapsed: TimeSpan;
}

type AmountUnit = keyof Amount;

const UNITS: [unit: AmountUnit, size: number, names: string][] = [
  ["elapsed", 1, "ms millisecond milliseconds"],
  ["elapsed", 1000, "s sec secs second seconds"],
  ["elapsed", 60_000, "m min mins minute minutes"],
  ["elapsed", 3_600_000, "h hr hrs hour hours"],
  ["days", 1, "d day days"],
  ["days", 7, "w wk wks week weeks"],
  ["days", 14, "fortnight fortnights"],
  ["months", 1, "month months"],
  ["years", 1, "y yr yrs year years"],
];

const UNITS_BY_NAME: Record<string, { unit: AmountUnit; size: number }> =
  Object.fromEntries(
    UNITS.flatMap(([unit, size, names]) =>
      names.split(" ").map((name) => [name, { unit, size }]),
    ),
  );

const countUp = (words: string, step: number, start: number): Record<string, number> =>
  Object.fromEntries(words.split(" ").map((word, i) => [word, start + i * step]));

const ONES = countUp("one two three four five six seven eight nine", 1, 1);
const TEENS = countUp(
  "ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen",
  1,
  10,
);
const TENS = countUp("twenty thirty forty fifty sixty seventy eighty ninety", 10, 20);

/** Reads `2`, `2.5`, `twenty-five`, `an`, or `a couple of`. */
const readCount = (cursor: Cursor): number | null => {
  const digits = cursor.token("number");
  if (digits != null) return digits.ordinal ? null : digits.value;
  if (cursor.words("a couple of") || cursor.words("couple of")) return 2;
  if (cursor.words("a hundred") || cursor.words("one hundred")) return 100;
  if (cursor.word("a", "an") != null) return 1;
  const tens = cursor.lookup(TENS);
  if (tens == null) return cursor.lookup(TEENS) ?? cursor.lookup(ONES);
  const ones = cursor.attempt((c) => {
    c.word("-");
    return c.lookup(ONES);
  });
  return tens + (ones ?? 0);
};

const FRACTIONS: [phrase: string, value: number][] = [
  ["three quarters of", 0.75],
  ["half of", 0.5],
  ["half", 0.5],
  ["a quarter of", 0.25],
  ["quarter of", 0.25],
  ["quarter", 0.25],
];

/** Reads one count and its unit: `2h`, `half an hour`, `an hour and a half`. */
const readPart = (cursor: Cursor): Amount | null => {
  let count: number | null = null;
  for (const [phrase, value] of FRACTIONS)
    if (cursor.words(phrase)) {
      cursor.word("a", "an", "one");
      count = value;
      break;
    }
  count ??= readCount(cursor);
  if (count == null) return null;
  if (cursor.words("and a half")) count += 0.5;
  const found = cursor.lookup(UNITS_BY_NAME);
  if (found == null) return null;
  if (cursor.words("and a half")) count += 0.5;
  const { unit, size } = found;
  const amount: Amount = { years: 0, months: 0, days: 0, elapsed: TimeSpan.ZERO };
  if (unit === "elapsed") {
    amount.elapsed = TimeSpan.milliseconds(count * size);
    return amount;
  }
  const whole = Math.trunc(count * size);
  const fraction = count * size - whole;
  amount[unit] = whole;
  if (unit === "days") amount.elapsed = TimeSpan.days(fraction);
  else if (unit === "years") amount.months = fraction * 12;
  // A part of a month has no one length.
  return unit === "months" && fraction !== 0 ? null : amount;
};

const MAX_AMOUNT = TimeSpan.days(200 * 365);

/** The length of an amount, with 30 days in a month and 365 in a year. */
const lengthOf = ({ years, months, days, elapsed }: Amount): TimeSpan =>
  TimeSpan.days(years * 365 + months * 30 + days).add(elapsed);

// A timestamp holds no time more than about 200 years from now.
const isValid = (amount: Amount): boolean =>
  Number.isInteger(amount.months) && lengthOf(amount).lessThan(MAX_AMOUNT);

/** Reads an amount of time: `2h 30m`, `1 week and 2 days`, `an hour and a half`. */
export const readAmount = (cursor: Cursor): Amount | null => {
  const total = readPart(cursor);
  if (total == null) return null;
  while (true) {
    const part = cursor.attempt((c) => {
      c.word("and");
      return readPart(c);
    });
    if (part == null) return isValid(total) ? total : null;
    total.years += part.years;
    total.months += part.months;
    total.days += part.days;
    total.elapsed = total.elapsed.add(part.elapsed);
  }
};

/** @returns whether the amount has no days or longer units. */
export const isElapsed = ({ years, months, days }: Amount): boolean =>
  years === 0 && months === 0 && days === 0;

/** Moves a wall clock by the calendar part of an amount, forward for a sign of 1. */
export const shift = (wall: Wall, amount: Amount, sign: number): Wall => {
  const { years, months, days } = amount;
  return add(add(wall, "month", sign * (years * 12 + months)), "day", sign * days);
};

/** @returns the span, or its negative for a sign of -1. */
export const signed = (span: TimeSpan, sign: number): TimeSpan =>
  sign < 0 ? span.mult(-1) : span;

/** An amount before now, with a sign of -1, or after now. */
export interface Offset {
  amount: Amount;
  sign: number;
}

/** Reads `2 hours ago`, `in 2 hours`, or `2 hours from now`. */
export const readOffset = (cursor: Cursor): Offset | null => {
  const isIn = cursor.word("in") != null;
  const amount = readAmount(cursor);
  if (amount == null) return null;
  if (isIn) return { amount, sign: 1 };
  if (cursor.word("ago") != null) return { amount, sign: -1 };
  return cursor.words("from now") ? { amount, sign: 1 } : null;
};

/**
 * Reads a duration in words, such as `an hour and a half` or `2 hours and 30 minutes`.
 * A month is 30 days and a year is 365.
 * @returns the span, or null when the text is anything else.
 */
export const parseAmount = (text: string): TimeSpan | null => {
  const amount = readAll(tokenize(text), [
    (cursor) => {
      cursor.word("for");
      return readAmount(cursor);
    },
  ]);
  return amount == null ? null : lengthOf(amount);
};
