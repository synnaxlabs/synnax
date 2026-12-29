// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds } from "@synnaxlabs/x";

import type { Coordinates } from "@/lineplot/aether/coordinates";

/** What an x axis with live data shows in a frame, which its next frame starts from. */
export interface View {
  /**
   * How the view moves with new data: "home" shows the live home view, "follow" slides
   * with the newest sample, and "stay" keeps its times.
   */
  motion: "home" | "follow" | "stay";
  /** The count of viewport resets that the view counts from. */
  resets: number;
  /** The x bounds of the viewport. */
  x: bounds.Bounds;
  /** The values at the edges of the view. */
  values: bounds.Bounds;
  /** The values between the newest sample and the end of a view that follows. */
  lead: number;
  newest: number;
  /** The windows of the axis that the coordinates place, before breaks open. */
  pieces: bounds.Bounds[];
  openBreaks: readonly number[];
  /** True when the gaps between the windows collapse. */
  collapsed: boolean;
  /** Set once the bounds the user gives the axis change, so the windows are old. */
  stale?: true;
  /** Set while the view shows the times it opened on and its data still loads. */
  opening?: true;
  coordinates: Coordinates;
}

export interface NextProps extends Pick<
  View,
  "resets" | "x" | "newest" | "pieces" | "openBreaks" | "collapsed"
> {
  /** Set while the plot is paused, so the view does not move. */
  hold: boolean;
  /** The values that the view opens on at a reset, or null for its x. */
  openValues: bounds.Bounds | null;
  /** Set while the axis does not know its home view yet. */
  loading: boolean;
  /** @returns the coordinates that place pieces across extent. */
  create: (pieces: bounds.Bounds[], extent?: bounds.Bounds) => Coordinates;
}

// A viewport rounds to 6 digits, or to 11 when it is thinner than 0.001.
const roundingOf = (x: bounds.Bounds): number => (bounds.span(x) < 1e-3 ? 1e-11 : 1e-6);

// slack returns the error of the home position of value from the rounding of the
// viewport and of 64-bit floats.
const slack = (c: Coordinates, x: bounds.Bounds, value: number): number => {
  const perDecimal = Math.abs(c.reverseHome(1) - c.reverseHome(0));
  return roundingOf(x) + (4 * Number.EPSILON * Math.abs(value)) / perDecimal;
};

const isAhead = (c: Coordinates, x: bounds.Bounds, newest: number): boolean =>
  c.home(newest) > x.upper + slack(c, x, newest);

const isHome = (x: bounds.Bounds): boolean => x.lower <= 1e-6 && x.upper >= 1 - 1e-6;

type Motion = Pick<View, "motion" | "values" | "lead">;

// motionOf returns how the view of x moves, given the newest sample that the plot shows
// in coordinates c. A view of the whole home view stays one.
const motionOf = (
  c: Coordinates,
  x: bounds.Bounds,
  newest: number,
  wasHome: boolean,
): Motion => {
  const values = c.reverseHomeBounds(x);
  const ahead = isAhead(c, x, newest);
  const unmoved = c.extent.lower === 0 && c.extent.upper === 1;
  if (isHome(x) && (wasHome || (unmoved && !ahead)))
    return { motion: "home", values, lead: 0 };
  if (ahead) return { motion: "stay", values, lead: 0 };
  // A view past the newest sample waits for the data to reach its end.
  const lead = newest < values.lower ? 0 : Math.max(0, values.upper - newest);
  return { motion: "follow", values, lead };
};

// open returns the motion and the coordinates of a view that opens on values, or the
// home view when a closed break hides all of values.
const open = (
  home: Coordinates,
  x: bounds.Bounds,
  values: bounds.Bounds,
  newest: number,
): Motion & Pick<View, "coordinates"> => {
  const coordinates = home.fit(values);
  if (coordinates === home) return { ...motionOf(home, x, newest, true), coordinates };
  return { ...motionOf(coordinates, x, newest, false), values, coordinates };
};

/**
 * @returns the view of the next frame after prev. A view that shows the newest sample
 * follows it, and any other view keeps its times. A change of the viewport counts
 * against the newest sample of prev, which is the one that the user saw.
 */
export const next = (prev: View | undefined, props: NextProps): View => {
  const { resets, x, pieces, openBreaks, collapsed, hold, loading, create } = props;
  const newest = hold && prev != null ? prev.newest : props.newest;
  // The windows keep their old bounds under a pause, so they stay old until it ends.
  const stale = hold ? prev?.stale : undefined;
  const state = { resets, x, newest, openBreaks, collapsed, stale };
  // openOn keeps the times while the data loads, as only the data gives the home view
  // and the newest sample.
  const openOn = (values: bounds.Bounds): View => {
    const base = { ...state, newest: props.newest, stale: undefined, pieces };
    const opened = open(create(pieces), x, values, props.newest);
    if (!loading) return { ...base, ...opened };
    return { ...base, ...opened, motion: "stay", lead: 0, values, opening: true };
  };
  if (prev?.resets !== resets) {
    if (props.openValues != null) return openOn(props.openValues);
    const coordinates = create(pieces);
    const motion = motionOf(coordinates, x, newest, true);
    return { ...state, ...motion, pieces, coordinates };
  }
  const sameBreaks =
    openBreaks.length === prev.openBreaks.length &&
    openBreaks.every((b, i) => b === prev.openBreaks[i]);
  const moved = !sameBreaks || !bounds.equals(x, prev.x);
  const shown = sameBreaks
    ? prev.coordinates
    : create(prev.pieces, prev.coordinates.extent);
  if (prev.opening === true)
    return openOn(moved ? shown.reverseHomeBounds(x) : prev.values);
  let current: Motion = prev;
  if (moved) {
    current = motionOf(shown, x, prev.newest, prev.motion === "home");
  } else if (prev.motion === "stay" && !isAhead(prev.coordinates, x, newest))
    current = motionOf(prev.coordinates, x, newest, false);
  const { motion, lead } = current;
  let { values } = current;
  if (motion === "home")
    return { ...state, motion, lead, values, pieces, coordinates: create(pieces) };
  const refit = prev.stale === true || prev.collapsed !== collapsed;
  if (!refit && (hold || motion === "stay")) {
    const coordinates = create(prev.pieces, prev.coordinates.extent);
    return { ...state, motion, lead, values, pieces: prev.pieces, coordinates };
  }
  const coordinates = create(pieces);
  const end = newest + lead;
  if (motion === "follow" && end > values.upper) {
    // The windows before a closed break do not move.
    const lower = coordinates.closedBetween(values.lower, values.upper)
      ? values.lower
      : end - bounds.span(values);
    values = { lower, upper: end };
  }
  return {
    ...state,
    motion,
    lead,
    values,
    pieces,
    coordinates: coordinates.fit(values),
  };
};
