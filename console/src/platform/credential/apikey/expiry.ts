// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth, TimeSpan, TimeStamp } from "@synnaxlabs/client";

const LIFETIMES = {
  "30d": TimeSpan.days(30),
  "90d": TimeSpan.days(90),
  "1y": TimeSpan.days(365),
} as const;

/** When a new API key expires, as the user picks it. */
export type Expiry = keyof typeof LIFETIMES | "custom" | "never";

const DEFAULT_LIFETIME: keyof typeof LIFETIMES = "90d";

/** The expiry a new API key gets unless the user picks another. */
const DEFAULT_EXPIRY: Expiry = DEFAULT_LIFETIME;

type Lifetime = auth.apiKey.Lifetime | null;

const fits = (expiry: Expiry, lifetime: Lifetime): boolean => {
  if (lifetime == null || expiry === "custom") return true;
  if (expiry === "never") return false;
  return LIFETIMES[expiry].lessThanOrEqual(lifetime.max);
};

const ORDER: Expiry[] = ["30d", "90d", "1y", "custom", "never"];

/**
 * @returns the expiries a user may pick under the Core's lifetime limit, which is null
 * when there is no limit.
 */
export const choices = (lifetime: Lifetime): Expiry[] =>
  ORDER.filter((e) => fits(e, lifetime));

/**
 * @returns the expiry to preselect: {@link DEFAULT_EXPIRY} when it fits within the
 * limit, else the longest preset that fits, else "custom".
 */
export const preselect = (lifetime: Lifetime): Expiry => {
  if (fits(DEFAULT_EXPIRY, lifetime)) return DEFAULT_EXPIRY;
  return choices(lifetime).findLast((e) => e !== "custom") ?? "custom";
};

/**
 * @returns how far from now the latest expiry that the Core accepts lies, or null when
 * there is no limit.
 */
export const reach = (now: TimeStamp, lifetime: Lifetime): TimeSpan | null =>
  lifetime == null ? null : now.span(auth.apiKey.longestExpiry(lifetime, now));

// A preset at the limit ends at the latest expiry the Core accepts.
const clamp = (span: TimeSpan, now: TimeStamp, lifetime: Lifetime): TimeStamp => {
  const longest = auth.apiKey.longestExpiry(lifetime, now);
  const at = now.add(span);
  return at.after(longest) ? longest : at;
};

/** @returns the custom expiry to preselect for a key created at now. */
export const preselectCustom = (now: TimeStamp, lifetime: Lifetime): TimeStamp =>
  clamp(LIFETIMES[DEFAULT_LIFETIME], now, lifetime);

/**
 * @returns when a key created at now expires: the custom time for "custom",
 * TimeStamp.MAX for "never", and for a preset its lifetime, ended no later than the
 * latest expiry the Core accepts.
 */
export const resolve = (
  expiry: Expiry,
  custom: TimeStamp,
  now: TimeStamp,
  lifetime: Lifetime,
): TimeStamp => {
  if (expiry === "never") return TimeStamp.MAX;
  if (expiry === "custom") return custom;
  return clamp(LIFETIMES[expiry], now, lifetime);
};

const RELATIVE = new Intl.RelativeTimeFormat("en", { numeric: "always" });

const UNITS = [
  { span: TimeSpan.DAY, name: "day" },
  { span: TimeSpan.HOUR, name: "hour" },
  { span: TimeSpan.MINUTE, name: "minute" },
] as const;

// Rounds up, so the label changes a whole unit before the expiry.
const count = (left: TimeSpan): { unit: (typeof UNITS)[number]; n: number } => {
  const unit = UNITS.find((u) => left.greaterThan(u.span)) ?? UNITS[2];
  return { unit, n: Math.ceil(Number(left.valueOf()) / Number(unit.span.valueOf())) };
};

/** @returns how long until expires, such as "in 12 days". */
export const relative = (expires: TimeStamp, now: TimeStamp): string => {
  const { unit, n } = count(now.span(expires));
  return RELATIVE.format(n, unit.name);
};

/**
 * @returns when the label of a key that expires at expires next changes, or null when
 * the key never expires or has expired.
 */
export const nextChange = (expires: TimeStamp, now: TimeStamp): TimeStamp | null => {
  if (expires.equals(TimeStamp.MAX) || !expires.after(now)) return null;
  const { unit, n } = count(now.span(expires));
  return expires.sub(unit.span.mult(n - 1));
};
