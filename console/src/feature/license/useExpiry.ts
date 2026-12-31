// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { license } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";

/** How long before a license expires the Console starts to warn. */
const LEAD_TIME = TimeSpan.days(30);

export interface Expiry {
  expired: boolean;
  /** How many full days ago the warning started. */
  day: number;
}

const resolve = (
  lic: license.License | undefined,
  now: TimeStamp,
): { expiry: Expiry | null; next: TimeStamp | null } => {
  // Synnax Desktop renews its own license, and reports a failed renewal itself.
  if (lic?.exp == null || lic.edition === "d") return { expiry: null, next: null };
  const exp = TimeStamp.seconds(lic.exp);
  const start = exp.sub(LEAD_TIME);
  if (now.before(start)) return { expiry: null, next: start };
  // A license with a version cap can cover the Core with no end after it expires.
  if (lic.maxVersion != null && !now.before(exp.add(LEAD_TIME)))
    return { expiry: null, next: null };
  const day = Number((now.valueOf() - start.valueOf()) / TimeSpan.DAY.valueOf());
  return {
    expiry: { expired: !now.before(exp), day },
    next: start.add(TimeSpan.days(day + 1)),
  };
};

/**
 * @returns how near its expiry an Enterprise license is, or null when no warning is
 * due. It stays current as time passes, by the clock of the enclosing ClockProvider.
 */
export const useExpiry = (lic: license.License | undefined): Expiry | null => {
  const now = useNow((now) => resolve(lic, now).next);
  return resolve(lic, now).expiry;
};
