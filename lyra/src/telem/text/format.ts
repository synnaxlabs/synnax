// Copyright 2026 Synnax Labs, Inc.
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
  TimeSpan,
  TimeStamp,
  type TimeZone,
} from "@synnaxlabs/x";

const DAY_MS = 86_400_000;

const WEEKDAY_FORMAT = new Intl.DateTimeFormat(undefined, { weekday: "long" });
const DATE_FORMAT = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
});
const YEAR_DATE_FORMAT = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  year: "numeric",
});

/**
 * @returns ts as a timestamp. A string with no zone and a `[year, month, day]` triple
 * read as local time, as the helpers here show local days.
 */
export const toLocal = (ts: CrudeTimeStamp): TimeStamp => {
  if (!Array.isArray(ts)) return new TimeStamp(ts, "local");
  const [year = 1970, month = 1, day = 1] = ts;
  return new TimeStamp(new Date(year, month - 1, day));
};

/** @returns the midnight that starts the local day of `ts`. */
export const startOfDay = (ts: CrudeTimeStamp): TimeStamp => {
  const date = toLocal(ts).date();
  date.setHours(0, 0, 0, 0);
  return new TimeStamp(date);
};

/** @returns midnight UTC of the local day of `ts`. */
export const toUTCDay = (ts: CrudeTimeStamp): TimeStamp => {
  const date = toLocal(ts).date();
  return new TimeStamp(
    new Date(Date.UTC(date.getFullYear(), date.getMonth(), date.getDate())),
  );
};

/** @returns the start of the local day that has the UTC date of `ts`. */
export const fromUTCDay = (ts: CrudeTimeStamp): TimeStamp => {
  const date = new TimeStamp(ts).date();
  return new TimeStamp(
    new Date(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate()),
  );
};

/**
 * The local date of `ts`: `Aug 21, 2026`, or `Aug 21` when `now` is given and in the
 * same year.
 */
export const formatDate = (ts: CrudeTimeStamp, now?: CrudeTimeStamp): string => {
  const stamp = toLocal(ts);
  const sameYear = now != null && stamp.localYear === toLocal(now).localYear;
  const format = sameYear ? DATE_FORMAT : YEAR_DATE_FORMAT;
  return format.format(stamp.date());
};

/**
 * Names the local day of `ts` the way a person would relative to `now`: `Today`,
 * `Yesterday`, `Tomorrow`, a weekday within six days, else `Aug 21`, with the year
 * appended only when it differs from the current one.
 */
export const describeDay = (ts: CrudeTimeStamp, now: CrudeTimeStamp): string => {
  const day = startOfDay(ts).date();
  const today = startOfDay(now).date();
  const days = Math.round((day.getTime() - today.getTime()) / DAY_MS);
  if (days === 0) return "Today";
  if (days === -1) return "Yesterday";
  if (days === 1) return "Tomorrow";
  if (Math.abs(days) <= 6) return WEEKDAY_FORMAT.format(day);
  return formatDate(ts, now);
};

/** @returns the first midnight in `timeZone` after `now`. */
export const nextMidnight = (
  now: CrudeTimeStamp,
  timeZone: TimeZone = "local",
): TimeStamp => {
  const date = (timeZone === "UTC" ? new TimeStamp(now) : toLocal(now)).date();
  if (timeZone === "UTC") date.setUTCHours(24, 0, 0, 0);
  else date.setHours(24, 0, 0, 0);
  return new TimeStamp(date);
};

/**
 * The local time of day: `14:05`, then `:32` when seconds are set, then the fractional
 * groups of `TimeStamp.toPreciseString` when they are set. Digits below `resolution`
 * are dropped first.
 */
export const formatTime = (ts: CrudeTimeStamp, resolution?: CrudeTimeSpan): string => {
  const stamp = toLocal(ts);
  const shown = resolution == null ? stamp : stamp.truncate(new TimeSpan(resolution));
  const full = shown.toPreciseString("local").slice(11);
  return full.endsWith(":00") ? full.slice(0, 5) : full;
};
