// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeTimeStamp, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { useLayoutEffect, useState } from "react";

import { useClock } from "@/hooks/clock";

// A timer does not count the time that the computer sleeps, so a long wait reads the
// clock again at this interval.
const MAX_WAIT_MS = TimeSpan.MINUTE.milliseconds;

/**
 * @returns the current time of {@link useClock}, held as state. The caller re-renders
 * at the instant `next(now)` returns, or never when it returns null. `next` must be
 * pure and return an instant after `now`. When that instant has already passed, such
 * as when an input to `next` changes under an old time, the time catches up before the
 * browser paints. After the computer sleeps, the time catches up within a minute.
 *
 * @example const now = useNow((now) => now.add(TimeSpan.SECOND));
 */
export const useNow = (next: (now: TimeStamp) => CrudeTimeStamp | null): TimeStamp => {
  const clock = useClock();
  const [now, setNow] = useState(clock);
  const nextInstant = next(now);
  const instant = nextInstant == null ? null : new TimeStamp(nextInstant).valueOf();
  useLayoutEffect(() => {
    if (instant == null) return;
    let timeout: ReturnType<typeof setTimeout> | undefined;
    const wait = (): void => {
      const current = clock();
      if (instant <= current.valueOf()) {
        setNow(current);
        return;
      }
      const remaining = new TimeSpan(instant - current.valueOf());
      timeout = setTimeout(
        wait,
        Math.min(Math.ceil(remaining.milliseconds), MAX_WAIT_MS),
      );
    };
    wait();
    return () => clearTimeout(timeout);
  }, [clock, now, instant]);
  return now;
};
