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

const heldYZ = z.object({
  ...boundsZ.shape,
  /** The keys of the lines that the values are for. They do not hold for a new line. */
  lines: z.array(z.string()),
  /** The unit of the values. Empty when the axis had none. */
  units: z.string().default(""),
});
/** The values that a y axis shows in a held view. */
export type HeldY = z.infer<typeof heldYZ>;

// An axis with no entry opens at its normal bounds.
const heldYAxesZ = z.record(z.string(), heldYZ);

const heldViewZ = z.discriminatedUnion("variant", [
  /** The exact times and values of a view on a time axis. */
  z.object({
    variant: z.literal("time"),
    timeRange: numericTimeRangeZ,
    /** The values of each y axis of x1, by the key of the axis. */
    y: heldYAxesZ,
  }),
  /** The same on a relative axis, with x in nanoseconds from the zero of each range. */
  z.object({ variant: z.literal("relative"), x: boundsZ, y: heldYAxesZ }),
]);
/**
 * A view that keeps its times and values, whatever its home view is. A plot with
 * several x axes holds only x1, and the others open at their home view.
 */
export type HeldView = z.infer<typeof heldViewZ>;

/** The state of a plot that opens on a held view, or null. */
export const openZ = heldViewZ.nullable().default(null);

/** A view of a plot that outlives its mount. A plot that mounts with it shows it. */
export const persistedViewZ = z.discriminatedUnion("variant", [
  /** Decimal positions across the home view, which can follow the newest data. */
  z.object({ variant: z.literal("position"), x: boundsZ, y: boundsZ }),
  ...heldViewZ.options,
]);
export type PersistedView = z.infer<typeof persistedViewZ>;

/** The view of a plot that is not zoomed or panned. */
export const HOME_VIEW: PersistedView = {
  variant: "position",
  x: bounds.DECIMAL,
  y: bounds.DECIMAL,
};

/** @returns view when it is held, or null when it is a position. */
export const heldOf = (view: PersistedView): HeldView | null =>
  view.variant === "position" ? null : view;

/** @returns the held view of values on an x axis of type, or null for other types. */
export const hold = (
  type: string,
  { lower, upper }: bounds.Bounds,
  y: Record<string, HeldY>,
): HeldView | null => {
  if (type === "time")
    return { variant: "time", timeRange: { start: lower, end: upper }, y };
  if (type === "relative") return { variant: "relative", x: { lower, upper }, y };
  return null;
};

/** @returns the x values of view, or null on an axis of a type that they do not fit. */
export const xValuesOf = (
  type: string,
  view: HeldView | null,
): bounds.Bounds | null => {
  if (view?.variant !== type) return null;
  if (view.variant === "relative") return view.x;
  return { lower: view.timeRange.start, upper: view.timeRange.end };
};

/** @returns the viewport of view. A held view takes all of the viewport. */
export const viewportOf = (view: PersistedView): box.Box => {
  const { x, y } =
    view.variant === "position" ? view : { x: bounds.DECIMAL, y: bounds.DECIMAL };
  return box.reRoot(
    box.construct({ x: x.lower, y: y.lower }, { x: x.upper, y: y.upper }),
    location.BOTTOM_LEFT,
  );
};
