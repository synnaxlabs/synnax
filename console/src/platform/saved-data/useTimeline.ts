// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useResize, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import { dimensions, type TimeRange } from "@synnaxlabs/x";
import { type RefCallback, useEffect, useLayoutEffect, useRef, useState } from "react";

import { type Bar, loadBars, type Piece, useLoaded } from "@/platform/saved-data/data";
import {
  createLayout,
  type DrawnBar,
  type DrawnRange,
  drawRanges,
  type Layout,
  perPixel,
  place,
  type PlacedRange,
  type Point,
  rangeAt,
  type Strip,
  timeAt,
} from "@/platform/saved-data/layout";
import {
  between,
  pan,
  type Step,
  type View,
  viewFor,
  zoom,
} from "@/platform/saved-data/time";

const ZOOM_MS = 150;
const WHEEL_ZOOM = 0.003;
const HEADROOM = 1.12;
const NO_BARS: Bar[] = [];

const keyOf = ({ start, end }: View): string => `${start} ${end}`;

// Each of these is a hook of its own. In the hook below, the compiler would keep none
// of their results, and each move of the pointer would place every range again.
const useStrip = (ranges: DrawnRange[]): Strip => place(ranges);
const useDrawn = (layout: Layout, ranges: PlacedRange[]): DrawnBar[] =>
  drawRanges(layout, ranges);
const useBarsIn = (view: View, bars: Bar[] = NO_BARS): Bar[] =>
  bars.filter(({ start, end }) => end > view.start && start < view.end);

export interface TimelineParams {
  channels: channel.Key[];
  /** All the time to show. */
  stored: TimeRange;
  /** The time to zoom to, at first and when it changes. Without it, that is all. */
  focus?: TimeRange;
  ranges: DrawnRange[];
  /** The stretches of time to measure apart, in order of time. */
  pieces: Piece[];
  /** Loads the bars again when it changes. */
  revision?: string;
}

/** What a {@link Timeline} draws, and where. */
export interface TimelineState {
  layout: Layout;
  /** The size of the surface, or zero until it is on screen. */
  size: dimensions.Dimensions;
  all: View;
  /** The ranges by start, and those in view with their place on screen. */
  ranges: PlacedRange[];
  drawn: DrawnBar[];
  /** The bars in view. */
  bars: Bar[];
  /** Where the pointer is, and the range and the bar under it. */
  pointer?: Point;
  overRange?: PlacedRange;
  overBar?: Bar;
  /** The time that a bar stands for. Absent until the bars load. */
  step?: Step;
  /** The largest size on the axis. */
  most: number;
  /** Why the bars did not load. */
  error?: Error;
  retry: () => void;
  /** Whether the view leaves out some of the time. */
  zoomed: boolean;
  zoomTo: (view: View) => void;
  /** Shows all the time, or goes home when it shows that already. */
  toggleZoom: () => void;
  /** Whether the view is on its way to another one. */
  zooming: boolean;
  /**
   * Keeps the view as it is on screen until release, for a press on the timeline. New
   * data or a new focus in between zooms on the release.
   */
  grab: () => void;
  release: () => void;
  /** Keeps the view in place when the focus goes away. */
  hold: () => void;
  rangeAt: (point: Point) => PlacedRange | undefined;
  /** @returns the bar whose time is at the point, however high the bar is. */
  barAt: (point: Point) => Bar | undefined;
  setPointer: (pointer?: Point) => void;
  resizeRef: RefCallback<HTMLDivElement>;
  surfaceRef: RefCallback<HTMLDivElement>;
}

/** Holds the view of a {@link Timeline}, and loads the bars for it. */
export const useTimeline = ({
  channels,
  stored,
  focus,
  ranges,
  pieces,
  revision,
}: TimelineParams): TimelineState => {
  const client = Synnax.use();
  const all = viewFor(stored);
  const home = viewFor(stored, focus);
  const [view, setView] = useState(home);
  const [size, setSize] = useState<dimensions.Dimensions>(dimensions.ZERO);
  const [pointer, setPointer] = useState<Point>();
  const [zooming, setZooming] = useState(false);
  const [grabbed, setGrabbed] = useState(false);
  const motion = useRef(0);
  // A dialog scales in, so its box on screen starts out smaller than its layout.
  const resizeRef = useResize<HTMLDivElement>((_, el) =>
    setSize({ width: el.clientWidth, height: el.clientHeight }),
  );

  const strip = useStrip(ranges);
  const layout = createLayout(view, strip.height, size.width, size.height);
  const drawn = useDrawn(layout, strip.ranges);
  const width = layout.right - layout.left;
  const parts = pieces.map((p) => `${keyOf(p)} ${p.kind}`).join();
  const loaded = useLoaded(
    client == null || width === 0
      ? null
      : `${channels.join()} ${keyOf(view)} ${width} ${parts}`,
    async () => await loadBars(client!, channels, view, width, pieces),
    { revision },
  );
  const bars = useBarsIn(view, loaded.value?.bars);

  const stop = (): void => {
    cancelAnimationFrame(motion.current);
    setZooming(false);
  };
  const zoomTo = (to: View): void => {
    cancelAnimationFrame(motion.current);
    setZooming(true);
    const from = view;
    const began = performance.now();
    const advance = (at: number): void => {
      // On a busy page, the time of the first frame can be before the zoom began.
      const t = Math.min(1, Math.max(0, at - began) / ZOOM_MS);
      setView(between(from, to, 1 - (1 - t) ** 3));
      if (t < 1) motion.current = requestAnimationFrame(advance);
      else setZooming(false);
    };
    motion.current = requestAnimationFrame(advance);
  };
  useEffect(() => () => cancelAnimationFrame(motion.current), []);

  const focusKey = focus?.toString();
  // State, and not a ref, so that a hold lands in the same render as the new focus. A
  // layout effect leaves no time for a press before it runs.
  const [last, setLast] = useState({ focusKey, all });
  useLayoutEffect(() => {
    if (grabbed) return;
    const moved = last.focusKey !== focusKey;
    if (!moved && keyOf(last.all) === keyOf(all)) return;
    setLast({ focusKey, all });
    const wasAll = keyOf(view) === keyOf(last.all);
    const isEmpty = view.end <= all.start || view.start >= all.end;
    if (moved) zoomTo(home);
    // A view that the user zoomed to stays in place when there is more data.
    else if (wasAll || isEmpty) zoomTo(all);
  });
  const hold = (): void => setLast((prev) => ({ ...prev, focusKey: undefined }));
  const grab = (): void => {
    stop();
    // The last step of a zoom can still wait for its render.
    setView(view);
    setGrabbed(true);
  };

  const wheelRef = useSyncedRef((e: WheelEvent, el: HTMLDivElement) => {
    e.preventDefault();
    stop();
    const x = e.clientX - el.getBoundingClientRect().left;
    setView((prev) => {
      const at = { ...layout, view: prev };
      if (Math.abs(e.deltaX) > Math.abs(e.deltaY))
        return pan(prev, all, e.deltaX * perPixel(at));
      return zoom(prev, all, Math.exp(e.deltaY * WHEEL_ZOOM), timeAt(at, x));
    });
  });
  // React adds its wheel handlers as passive, and those cannot stop the scroll.
  const surfaceRef: RefCallback<HTMLDivElement> = (el) => {
    if (el == null) return;
    const handleWheel = (e: WheelEvent): void => wheelRef.current(e, el);
    el.addEventListener("wheel", handleWheel, { passive: false });
    return () => el.removeEventListener("wheel", handleWheel);
  };

  const zoomed = view.start > all.start || view.end < all.end;
  const barAt = ({ x, y }: Point): Bar | undefined => {
    const { left, right, top, bottom } = layout;
    if (y < top || y > bottom || x < left || x > right) return undefined;
    const time = timeAt(layout, x);
    return bars.find(({ start, end }) => time >= start && time < end);
  };
  return {
    layout,
    size,
    all,
    ranges: strip.ranges,
    drawn,
    bars,
    pointer,
    overRange: pointer == null ? undefined : rangeAt(drawn, pointer),
    overBar: pointer == null ? undefined : barAt(pointer),
    step: loaded.value?.step,
    most: bars.reduce((most, bar) => Math.max(most, bar.size), 0) * HEADROOM,
    error: loaded.error,
    retry: loaded.retry,
    zoomed,
    zoomTo,
    toggleZoom: () => zoomTo(zoomed ? all : home),
    zooming,
    grab,
    release: () => setGrabbed(false),
    hold,
    rangeAt: (point) => rangeAt(drawn, point),
    barAt,
    setPointer,
    resizeRef,
    surfaceRef,
  };
};
