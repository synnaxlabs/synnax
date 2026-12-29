// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DAY_MS, HOUR_MS } from "@/input/time/calendar";
import type { Cursor } from "@/input/time/tokens";

type Meridiem = "am" | "pm";

interface TimeOfDay {
  time: number;
  meridiem?: Meridiem;
  /** The time can be in the other half of the day, as `2:30` can. */
  loose?: boolean;
  /** The time is a number alone, as the `1` of `1 to 2pm`. */
  bare?: boolean;
}

const HALF_DAY_MS = 12 * HOUR_MS;

const NAMED_TIMES: Record<string, TimeOfDay> = {
  noon: { time: HALF_DAY_MS, meridiem: "pm" },
  midday: { time: HALF_DAY_MS, meridiem: "pm" },
  midnight: { time: 0, meridiem: "am" },
};

const MERIDIEMS: Record<string, Meridiem> = { am: "am", pm: "pm" };

const inHalf = (time: number, meridiem: Meridiem): number =>
  (time % HALF_DAY_MS) + (meridiem === "pm" ? HALF_DAY_MS : 0);

/** Reads `1pm`, `13:00`, `noon`, or a number alone. */
const readTimeOrNumber = (cursor: Cursor): TimeOfDay | null => {
  cursor.word("at", "@");
  const named = cursor.lookup(NAMED_TIMES);
  if (named != null) return named;
  const clock = cursor.token("clock");
  const hour = clock == null ? cursor.integer(1, 12) : null;
  const time = clock?.value ?? (hour == null ? null : hour * HOUR_MS);
  if (time == null) return null;
  const isHalf = time >= HOUR_MS && time < 13 * HOUR_MS;
  const meridiem = cursor.lookup(MERIDIEMS) ?? undefined;
  if (meridiem != null)
    return isHalf ? { time: inHalf(time, meridiem), meridiem } : null;
  // A time such as `09:30` is on the 24-hour clock.
  return { time, loose: isHalf && clock?.padded !== true, bare: clock == null };
};

/** Reads a time of day, as milliseconds: `1pm`, `13:00`, `noon`. */
export const readTime = (cursor: Cursor): number | null => {
  const read = readTimeOrNumber(cursor);
  return read == null || read.bare ? null : read.time;
};

/** The words and marks between the two ends of a range. */
export const SEPARATORS = ["to", "until", "till", "through", "-", "–", "→"];

/** Reads the words that open and split a range, around its two ends. */
export const readPair = <T>(
  cursor: Cursor,
  read: (cursor: Cursor) => T | null,
): [T, T] | null => {
  const isBetween = cursor.word("between") != null;
  if (!isBetween) cursor.word("from");
  const from = read(cursor);
  if (from == null) return null;
  if (cursor.word(...(isBetween ? ["and"] : SEPARATORS)) == null) return null;
  const to = read(cursor);
  return to == null ? null : [from, to];
};

/**
 * Reads two times of one day: `1pm to 3pm`, `1-2pm`, `9:30-10:15am`. A time that can be
 * in either half of the day takes the half that puts it next to the other time.
 */
export const readTimes = (cursor: Cursor): [from: number, to: number] | null => {
  const pair = readPair(cursor, readTimeOrNumber);
  if (pair == null) return null;
  const [from, to] = pair;
  if (from.loose && to.meridiem != null) {
    const time = inHalf(from.time, to.meridiem);
    return [time < to.time ? time : (time + HALF_DAY_MS) % DAY_MS, to.time];
  }
  if (to.loose && from.meridiem != null) {
    const time = inHalf(to.time, from.meridiem);
    return [from.time, time > from.time ? time : (time + HALF_DAY_MS) % DAY_MS];
  }
  return from.bare || to.bare ? null : [from.time, to.time];
};
