// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type auth,
  type CrudeTimeSpan,
  type CrudeTimeStamp,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/client";
import { Telem } from "@synnaxlabs/lyra/telem";

const LIFETIMES = {
  "30d": TimeSpan.days(30),
  "90d": TimeSpan.days(90),
  "1y": TimeSpan.days(365),
} as const;

/** When a new API key expires, as the user picks it. */
export type Expiry = keyof typeof LIFETIMES | "custom" | "longest";

/** The expiry a new API key gets unless the user picks another. */
const DEFAULT_EXPIRY: keyof typeof LIFETIMES = "90d";

/** The Core's limit on the lifetime of a new key, or null when it sets none. */
type MaxLifetime = CrudeTimeSpan | null;

const fits = (expiry: Expiry, max: MaxLifetime): boolean => {
  if (max == null || expiry === "custom" || expiry === "longest") return true;
  return LIFETIMES[expiry].lessThanOrEqual(new TimeSpan(max));
};

const ORDER: Expiry[] = ["30d", "90d", "1y", "custom", "longest"];

/** @returns the expiries a user may pick under the Core's lifetime limit. */
export const choices = (max: MaxLifetime): Expiry[] =>
  ORDER.filter((e) => fits(e, max));

/**
 * @returns the expiry to preselect: {@link DEFAULT_EXPIRY} when it fits within the
 * limit, else the longest preset that fits, else "longest".
 */
export const preselect = (max: MaxLifetime): Expiry => {
  if (fits(DEFAULT_EXPIRY, max)) return DEFAULT_EXPIRY;
  return choices(max).findLast((e) => e in LIFETIMES) ?? "longest";
};

/**
 * @returns the custom expiry to preselect for a key created at now. Under a limit
 * shorter than the default, it stops an hour short of the limit, or half the limit when
 * that is under two hours, so a Core clock behind this one still accepts it.
 */
export const preselectCustom = (now: CrudeTimeStamp, max: MaxLifetime): TimeStamp => {
  const start = new TimeStamp(now);
  const preset = LIFETIMES[DEFAULT_EXPIRY];
  if (max == null) return start.add(preset);
  const limit = new TimeSpan(max);
  if (!limit.lessThan(preset)) return start.add(preset);
  const margin = limit.lessThan(TimeSpan.hours(2)) ? limit.div(2) : TimeSpan.HOUR;
  return start.add(limit).sub(margin);
};

/** @returns the expiry to send to the Core for what the user picked. */
export const resolve = (expiry: Expiry, custom: CrudeTimeStamp): auth.apiKey.Expiry => {
  if (expiry === "longest") return { type: "longest" };
  if (expiry === "custom") return { type: "at", value: new TimeStamp(custom) };
  return { type: "lifetime", value: LIFETIMES[expiry] };
};

const RELATIVE = new Intl.RelativeTimeFormat("en", { numeric: "always" });

const UNITS = [
  { span: TimeSpan.HOUR, name: "hour" },
  { span: TimeSpan.MINUTE, name: "minute" },
] as const;

// A label shows the time left, not the date, when no more than this is left.
const NEAR = TimeSpan.DAY;

// Rounds up, so the label changes a whole unit before the expiry.
const count = (left: TimeSpan): { unit: (typeof UNITS)[number]; n: number } => {
  const unit = UNITS.find((u) => left.greaterThan(u.span)) ?? UNITS[1];
  return { unit, n: Math.ceil(Number(left.valueOf()) / Number(unit.span.valueOf())) };
};

/**
 * @returns when a key that expires after now does so: "in 5 hours" or "in 30 minutes"
 * within a day, else its local date, such as "Mar 30, 2027".
 */
export const describe = (expires: CrudeTimeStamp, now: CrudeTimeStamp): string => {
  const left = new TimeStamp(now).span(expires);
  if (left.greaterThan(NEAR)) return Telem.Text.formatDate(expires);
  const { unit, n } = count(left);
  return RELATIVE.format(n, unit.name);
};

/**
 * @returns when the label of a key that expires at expires next changes, or null when
 * the key never expires or has expired.
 */
export const nextChange = (
  expires: CrudeTimeStamp,
  now: CrudeTimeStamp,
): TimeStamp | null => {
  const end = new TimeStamp(expires);
  if (end.equals(TimeStamp.MAX) || !end.after(now)) return null;
  const left = new TimeStamp(now).span(end);
  if (left.greaterThan(NEAR)) return end.sub(NEAR);
  const { unit, n } = count(left);
  return end.sub(unit.span.mult(n - 1));
};
