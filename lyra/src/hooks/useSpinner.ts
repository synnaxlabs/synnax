// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { useLayoutEffect, useState } from "react";

import { useClock } from "@/hooks/clock";

const DELAY = TimeSpan.milliseconds(150);
const MIN_SHOWN = TimeSpan.milliseconds(300);

/**
 * @returns whether to show a spinner for a load: from 150 ms after loading starts until
 * it stops, and for at least 300 ms. A load shorter than 150 ms shows no spinner, and a
 * spinner never flashes.
 */
export const useSpinner = (loading: boolean): boolean => {
  const clock = useClock();
  const [shownAt, setShownAt] = useState<TimeStamp | null>(null);
  // The delay can fire after the update that ends the load, before React renders it.
  // Both then land in one render, so drop a spinner that no loading render showed.
  const [shownWhileLoading, setShownWhileLoading] = useState(false);
  if (loading && shownWhileLoading !== (shownAt != null))
    setShownWhileLoading(shownAt != null);
  const dropped = !loading && shownAt != null && !shownWhileLoading;
  // A layout effect clears the delay in the commit that ends the load. A passive
  // effect runs later, so the delay can show the spinner after the load ended.
  useLayoutEffect(() => {
    if (dropped) {
      setShownAt(null);
      return;
    }
    if (loading && shownAt == null) {
      const t = setTimeout(() => setShownAt(clock()), DELAY.milliseconds);
      return () => clearTimeout(t);
    }
    if (loading || shownAt == null) return;
    const left = MIN_SHOWN.milliseconds - clock().span(shownAt).milliseconds;
    const t = setTimeout(() => setShownAt(null), Math.max(0, left));
    return () => clearTimeout(t);
  }, [clock, loading, shownAt, dropped]);
  return shownAt != null && !dropped;
};
