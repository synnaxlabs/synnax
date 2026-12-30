// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeRange,
  type CrudeTimeStamp,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import { getStage } from "@/ranger/stage";

/**
 * The shortest useful gap is the span of the parent divided by this. A shorter child is
 * a few pixels wide on a timeline of its parent. Such a gap is often only the delay
 * between two stops by hand.
 */
const SHORTEST_GAP_DIVISOR = 100;

/**
 * Suggests the time of a new child range, always inside the time of its parent. The
 * child of a running parent starts at `now` and ends with the parent. The child of any
 * other parent fills the time after the last of the children. When they leave no useful
 * time there, it fills the longest gap before or between them. When no gap is useful,
 * it takes the whole time of the parent.
 * @param parent - The time of the parent.
 * @param children - The times of the children that the parent has, in any order.
 */
export const childTimeRange = (
  parent: CrudeTimeRange,
  children: CrudeTimeRange[],
  now: CrudeTimeStamp = TimeStamp.now(),
): TimeRange => {
  const whole = new TimeRange(parent).makeValid();
  const { start, end } = whole;
  if (getStage(whole, now) === "in_progress") return new TimeRange(now, end);
  const shortest = whole.span.div(SHORTEST_GAP_DIVISOR);
  const isUseful = ({ span }: TimeRange) => span.greaterThanOrEqual(shortest);
  const taken = children
    .map((child) => new TimeRange(child).makeValid())
    .filter((child) => child.start.before(end) && child.end.after(start))
    .sort(TimeRange.sort);
  let free = start;
  let longest = new TimeRange(start, start);
  for (const child of taken) {
    const gap = new TimeRange(free, child.start);
    if (gap.span.greaterThan(longest.span)) longest = gap;
    free = TimeStamp.max(free, TimeStamp.min(child.end, end));
  }
  const rest = new TimeRange(free, end);
  if (isUseful(rest)) return rest;
  return isUseful(longest) ? longest : whole;
};
