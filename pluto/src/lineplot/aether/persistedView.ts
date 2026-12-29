// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, box, location, numericTimeRangeZ } from "@synnaxlabs/x";
import * as z from "zod";

const boundsZ = z.object({ lower: z.number(), upper: z.number() });

const timesZ = z.discriminatedUnion("variant", [
  /** Exact times. */
  z.object({ variant: z.literal("time"), timeRange: numericTimeRangeZ }),
  /** Exact times on a relative axis, in nanoseconds from the zero of each range. */
  z.object({ variant: z.literal("relative"), ...boundsZ.shape }),
]);
/** The times that x1 shows, whatever its home view is. */
export type Times = z.infer<typeof timesZ>;

/** The state of a plot that opens on exact times, or null. */
export const openTimesZ = timesZ.nullable().default(null);

const persistedXZ = z.discriminatedUnion("variant", [
  /** Decimal positions across the home view, which can follow the newest data. */
  z.object({ variant: z.literal("position"), ...boundsZ.shape }),
  ...timesZ.options,
]);
export type PersistedX = z.infer<typeof persistedXZ>;

/** A view of a plot that outlives its mount. A plot that mounts with it shows it. */
export const persistedViewZ = z.object({
  /**
   * What x1 shows. A plot with several x axes keeps only the view of x1 exactly: the
   * others open at their home view when x1 holds times.
   */
  x: persistedXZ.default({ variant: "position", ...bounds.DECIMAL }),
  /** Decimal positions across the home view of the y axes. */
  y: boundsZ.default(bounds.DECIMAL),
});
export type PersistedView = z.infer<typeof persistedViewZ>;

/** The view of a plot that is not zoomed or panned. */
export const HOME_VIEW: PersistedView = persistedViewZ.parse({});

/** @returns the times that x holds, or null when it holds a position. */
export const timesOf = (x: PersistedX): Times | null =>
  x.variant === "position" ? null : x;

/** @returns the times that shows values on an axis of type, or null for no times. */
export const toTimes = (
  type: string,
  { lower, upper }: bounds.Bounds,
): Times | null => {
  if (type === "time")
    return { variant: "time", timeRange: { start: lower, end: upper } };
  if (type === "relative") return { variant: "relative", lower, upper };
  return null;
};

/** @returns the values of times on an axis of type, or null for times of another type. */
export const valuesOf = (type: string, times: Times | null): bounds.Bounds | null => {
  if (times?.variant !== type) return null;
  if (times.variant === "relative") return { lower: times.lower, upper: times.upper };
  return { lower: times.timeRange.start, upper: times.timeRange.end };
};

/** @returns the viewport of view. Times take the full width of the viewport. */
export const viewportOf = ({ x, y }: PersistedView): box.Box => {
  const { lower, upper } = x.variant === "position" ? x : bounds.DECIMAL;
  return box.reRoot(
    box.construct({ x: lower, y: y.lower }, { x: upper, y: y.upper }),
    location.BOTTOM_LEFT,
  );
};
