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
