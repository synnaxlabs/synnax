// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, bounds, box, TimeRange, TimeStamp, type xy } from "@synnaxlabs/x";
import * as z from "zod";

import {
  align,
  AXES,
  type AxisLayoutContext,
  type AxisProps,
  BaseAxis,
  baseAxisStateZ,
  BREAKS,
  newestSample,
  type SegmentSnapshot,
} from "@/lineplot/aether/axis";
import {
  Coordinates,
  type Gap,
  join,
  spans,
  type Trace,
} from "@/lineplot/aether/coordinates";
import type { Strip } from "@/lineplot/aether/frame";
import {
  hold as holdView,
  type PersistedView,
  xValuesOf,
} from "@/lineplot/aether/persistedView";
import { next, type View } from "@/lineplot/aether/view";
import { YAxis, type YAxisLayout } from "@/lineplot/aether/YAxis";
import { range } from "@/lineplot/range/aether";
import { axis } from "@/vis/axis";
import { grid } from "@/vis/grid";
import { render } from "@/vis/render";

export const xAxisStateZ = baseAxisStateZ;

// The band over a seam ends this many pixels short of the mark on the axis.
const BAND_GAP = 2;

/**
 * Opens or closes the break of one gap, opens it only, opens or closes every break, or
 * sets the open breaks to the given gap starts.
 */
const breakActionZ = z.discriminatedUnion("variant", [
  z.object({
    variant: z.literal("toggle"),
    /** The lower bound of the gap, as the hit of the axis gives it. */
    lower: z.number(),
  }),
  z.object({ variant: z.literal("open"), lower: z.number() }),
  z.object({ variant: z.literal("all"), open: z.boolean() }),
  z.object({ variant: z.literal("set"), open: z.array(z.number()) }),
]);
export type BreakAction = z.infer<typeof breakActionZ>;

export const breaksRequestZ = z.object({
  action: breakActionZ,
  /** The viewport the action applies to. */
  viewport: box.box,
  /** Views the plot holds to return to, in the same space as the viewport. */
  held: z.array(box.box),
  /** The selection, in the same space as the viewport. */
  selection: box.box,
});
export type BreaksRequest = z.infer<typeof breaksRequestZ>;

/** The open breaks after a break action, and the boxes of its request mapped so each
 * holds the same values. */
export const breaksChangeZ = breaksRequestZ
  .omit({ action: true })
  .extend({ openBreaks: z.array(z.number()) });
export type BreaksChange = z.infer<typeof breaksChangeZ>;

/** The break under a press, by the lower bound of its gap. */
export const pickedBreakZ = z.object({
  variant: z.literal("break"),
  lower: z.number(),
});
export type PickedBreak = z.infer<typeof pickedBreakZ>;

// A click opens or closes a break within this many pixels of its mark.
const BREAK_HIT_DISTANCE = axis.BREAK_WIDTH / 2 + 2;

/** The plot state that sets the coordinates of an x axis. */
export type CoordinatesProps = Pick<
  AxisProps,
  "hold" | "viewport" | "resets" | "open" | "yFrame" | "breaksHidden" | "openBreaks"
>;

/** What an x axis draws in a frame. */
export interface XAxisLayout {
  coordinates: Coordinates;
  /** The gaps of the axis, or the gaps that its breaks hide while hidden. */
  gaps: readonly Gap[];
  plot: box.Box;
  /** The ticks of the axis, or null when the frame does not draw them. */
  axis: axis.Layout | null;
  /** The box of the ticks beside the plot, where the marks of the breaks sit. */
  ticks: box.Box | null;
  /** The height of the tallest range strip, which the bands of the breaks cross. */
  strip: number;
  /** The height of each range strip that draws in the frame, 0 for a hidden one. */
  strips: Strip[];
  yAxes: Array<{ element: YAxis; layout: YAxisLayout }>;
  /**
   * Each y axis followed by its lines and rules, then the range strips, of the
   * children that draw in the frame.
   */
  children: render.Entry<range.Picked>[];
  /** The first error that the axis or a child met. */
  error: Error | null;
  /**
   * The segments for a hold, or null to keep the last. `afterDraw` keeps them only
   * when the frame drew the ticks.
   */
  segmentSnapshot: SegmentSnapshot | null;
  /** The view of an axis with live data, or undefined. */
  view: View | undefined;
}

const PASSES = [AXES, BREAKS];

export class XAxis
  extends BaseAxis<typeof baseAxisStateZ, YAxis | range.Provider>
  implements render.Element<AxisLayoutContext, XAxisLayout, Gap, PickedBreak>
{
  static readonly TYPE = "XAxis";
  override schema = baseAxisStateZ;
  readonly passes = PASSES;

  /**
   * Lays out the axis and each y axis, line, rule, and range strip that draws in the
   * frame of ctx. An error does not stop the layout, so the axis still shows.
   */
  layout(ctx: AxisLayoutContext): XAxisLayout {
    const { plot, canvases } = ctx;
    const { coordinates, traces, error, segmentSnapshot, view } =
      this.iCoordinates(ctx);
    const segments = coordinates.segments.map(({ position, scale }) => ({
      position,
      decimalToDataScale: scale.reverse(),
    }));
    const openBreaks = coordinates.gaps
      .filter((g) => g.open)
      .map((g) => coordinates.mark(g));
    const layout: XAxisLayout = {
      coordinates,
      gaps: this.gaps(coordinates, traces, ctx),
      plot,
      axis: this.layoutAxis(ctx, segments[0].decimalToDataScale, segments, openBreaks),
      ticks: this.ticks(ctx),
      strip: 0,
      strips: [],
      yAxes: [],
      children: [],
      error,
      segmentSnapshot,
      view,
    };
    const yCtx = {
      ...ctx,
      coordinates,
      held: isHeld(view, ctx.hold),
      wasHeld: isHeld(this.internal.view, ctx.hold),
    };
    this.yAxes.forEach((element) => {
      try {
        const y = element.layout(yCtx);
        layout.yAxes.push({ element, layout: y });
        layout.children.push(render.entry(element, y), ...y.children);
        layout.error ??= y.error;
      } catch (e) {
        layout.error ??= e as Error;
      }
    });
    const clamped = bounds.intersection([
      coordinates.bounds,
      TimeRange.MAX.numericBounds,
    ]);
    const newest = newestSample(traces);
    const rangeCtx = {
      ...ctx,
      coordinates,
      region: plot,
      timeRange: new TimeRange(clamped.lower, clamped.upper),
      newest: newest == null ? undefined : new TimeStamp(newest),
    };
    this.ranges.forEach((el) => {
      if (!render.drawsOn(el.passes, canvases)) return;
      try {
        const r = el.layout(rangeCtx);
        const size = el.state.visible ? r.height : 0;
        layout.strip = Math.max(layout.strip, size);
        layout.strips.push({ key: `${el.type}-${el.key}`, size });
        layout.children.push(render.entry(el, r));
      } catch (e) {
        layout.error ??= e as Error;
      }
    });
    return layout;
  }

  /** Keeps the view of layout when its frame drew the ticks, as BaseAxis does. */
  override afterDraw(layout: XAxisLayout): void {
    super.afterDraw(layout);
    if (layout.axis != null) this.internal.view = layout.view;
  }

  /**
   * @returns the gap whose break is under point. In the breaks pass, it is a closed gap
   * whose band runs through the plot or a range strip. In the axes pass, it is any gap
   * whose mark is on the ticks.
   */
  hit(layout: XAxisLayout, point: xy.XY, pass: render.Pass): Gap | null {
    const { coordinates, plot, ticks } = layout;
    const onTicks = pass === AXES;
    const area = onTicks ? ticks : this.band(layout);
    if (area == null || !box.contains(area, point)) return null;
    const width = box.width(plot);
    const position = (point.x - box.left(plot)) / width;
    return coordinates.gapAt(position, BREAK_HIT_DISTANCE / width, !onTicks);
  }

  draw(layout: XAxisLayout, { pass }: render.DrawContext<Gap>): void {
    if (pass === AXES) this.drawAxis(layout.axis);
    else this.drawBreaks(layout);
  }

  pick(_: XAxisLayout, hit: Gap): PickedBreak {
    return { variant: "break", lower: hit.bounds.lower };
  }

  /**
   * @returns the open breaks after the action of req, and the boxes of req mapped so
   * each holds the same values, or null when the action changes nothing.
   */
  breaks(props: CoordinatesProps, req: BreaksRequest): BreaksChange | null {
    const { action, viewport } = req;
    const before = this.shown({ ...props, viewport });
    const shown = before.gaps.filter((g) => g.open).map((g) => g.bounds.lower);
    let openBreaks: number[];
    if (action.variant === "all")
      openBreaks = action.open ? before.gaps.map((g) => g.bounds.lower) : [];
    else if (action.variant === "set") openBreaks = action.open;
    else {
      const gap = before.gaps.find((g) => g.bounds.lower === action.lower);
      if (gap == null || (gap.open && action.variant === "open")) return null;
      const { lower } = gap.bounds;
      openBreaks = gap.open ? shown.filter((l) => l !== lower) : [...shown, lower];
    }
    if (array.equalAsSets(openBreaks, props.openBreaks)) return null;
    const after = this.shown({ ...props, openBreaks, viewport: box.DECIMAL });
    const view = (b: box.Box) => remap(before, after, b, true);
    return {
      openBreaks,
      viewport: view(viewport),
      held: req.held.map(view),
      selection: remap(before, after, req.selection, false),
    };
  }

  /**
   * @returns the viewport of props for a later mount: its times and values when the
   * view keeps them, as in a pause, or else its position across the current home view.
   */
  persistedView(props: CoordinatesProps): PersistedView {
    const { viewport, hold } = props;
    const { view, traces } = this.iCoordinates(props);
    if (view == null || view.motion === "home") return positionOf(viewport);
    if (isHeld(view, hold)) {
      const y = this.yAxes.flatMap((el) => {
        const values = el.heldValues(props);
        return values == null ? [] : [[el.axisKey, values] as const];
      });
      const held = holdView(this.state.type, view.values, Object.fromEntries(y));
      if (held != null) return held;
    }
    const [pieces] = this.iSegments(hold, () => traces, view.collapsed);
    return positionOf(remap(view.coordinates, place(pieces, props), viewport, true));
  }

  /**
   * @returns the values that the closed break at a decimal position across the plot
   * hides, or null.
   */
  static hiddenAt(
    coordinates: Coordinates,
    position: number,
    plot: box.Box,
  ): bounds.Bounds | null {
    const hit = BREAK_HIT_DISTANCE / box.width(plot);
    return coordinates.gapAt(position, hit, true)?.bounds ?? null;
  }

  get yAxes(): readonly YAxis[] {
    return this.childrenOfType<YAxis>(YAxis.TYPE);
  }

  get ranges(): readonly range.Provider[] {
    return this.childrenOfType<range.Provider>(range.Provider.TYPE);
  }

  /** Has each line tell the page what it lost at now. */
  checkLost(now: TimeStamp): void {
    this.yAxes.forEach((el) => el.checkLost(now));
  }

  get loading(): boolean {
    return this.yAxes.some((el) => el.loading);
  }

  get fetching(): boolean {
    return this.yAxes.some((el) => el.fetching);
  }

  bounds(hold: boolean): bounds.Bounds {
    const [bound, err] = this.iBounds(hold, this.traces.bind(this));
    if (err != null) throw err;
    return bound;
  }

  // shown returns the coordinates that the boxes of the plot are in: those of the last
  // frame when it holds a view, with the open breaks of props.
  private shown(props: CoordinatesProps): Coordinates {
    const { view } = this.internal;
    if (view?.resets !== props.resets) return this.coordinates(props);
    return place(view.pieces, props, view.coordinates.extent);
  }

  // gaps returns the gaps of coordinates, or the gaps that the breaks hide while
  // hidden.
  private gaps(
    coordinates: Coordinates,
    traces: Trace[],
    { breaksHidden, openBreaks }: CoordinatesProps,
  ): readonly Gap[] {
    if (!breaksHidden || this.state.type !== "time") return coordinates.gaps;
    return join(this.segments(traces, true), openBreaks).gaps;
  }

  /**
   * @returns the coordinates of the axis for the viewport.
   * @throws {Error} if reading the traces or the bounds of the axis fails.
   */
  coordinates(props: CoordinatesProps): Coordinates {
    const { coordinates, error } = this.iCoordinates(props);
    if (error != null) throw error;
    return coordinates;
  }

  // iCoordinates returns the coordinates and the traces with the error that the traces
  // or the bounds met, so a frame can draw the axis before it reports the error.
  private iCoordinates({
    hold,
    viewport,
    resets,
    open,
    breaksHidden,
    openBreaks,
  }: CoordinatesProps): {
    coordinates: Coordinates;
    traces: Trace[];
    error: Error | null;
    segmentSnapshot: SegmentSnapshot | null;
    view: View | undefined;
  } {
    const { type } = this.state;
    const [traces, err] = this.iTraces();
    const collapsed = !breaksHidden && type === "time";
    const [pieces, boundsErr, segmentSnapshot] = this.iSegments(
      hold,
      () => traces,
      collapsed,
    );
    const aligned = align(traces);
    const create = (p: bounds.Bounds[], extent?: bounds.Bounds): Coordinates => {
      const { segments, gaps } = join(p, openBreaks);
      const s = spans(aligned, type, segments);
      return new Coordinates(segments, viewport, s, gaps, extent);
    };
    const prev = this.internal.view;
    const openValues = xValuesOf(type, open);
    let newest = newestSample(traces) ?? prev?.newest;
    // An axis with no live data has a view only to show the times it opens on.
    if (openValues != null && (prev == null || prev.opening === true))
      newest = newestSample(traces) ?? pieces[pieces.length - 1].upper;
    const view =
      newest == null
        ? undefined
        : next(prev, {
            x: box.xBounds(viewport),
            resets,
            newest,
            pieces,
            openBreaks,
            collapsed,
            hold,
            openValues,
            loading: traces.length === 0 || traces.some((t) => t.loading),
            create,
          });
    return {
      coordinates: view?.coordinates ?? create(pieces),
      traces,
      error: err ?? boundsErr,
      segmentSnapshot,
      view,
    };
  }

  // iTraces returns the traces, or none with the error that reading them met.
  private iTraces(): [Trace[], Error | null] {
    try {
      return [this.traces(), null];
    } catch (e) {
      return [[], e as Error];
    }
  }

  // drawBreaks draws a band over each seam in view, through the plot and the range
  // strip, so a line stops short of the seam on each side. The band ends short of the
  // mark on the axis, which it would hide.
  private drawBreaks(layout: XAxisLayout): void {
    const { plot, coordinates } = layout;
    if (coordinates.segments.length < 2) return;
    const { theme, render: r } = this.internal;
    const { upper2d } = r;
    const band = this.band(layout);
    const top = box.top(band);
    const bottom = box.bottom(band);
    coordinates.segments.slice(1).forEach(({ position }) => {
      const x = box.left(plot) + position.lower * box.width(plot);
      if (x <= box.left(plot) || x >= box.right(plot)) return;
      const lower = x - axis.BREAK_WIDTH / 2;
      const upper = x + axis.BREAK_WIDTH / 2;
      upper2d.box({
        region: box.construct({ x: lower, y: top }, { x: upper, y: bottom }),
        fill: theme.colors.gray.l2,
      });
      [lower, upper].forEach((edge) => {
        const crisp = Math.round(edge) + 0.5;
        upper2d.line({
          stroke: theme.colors.gray.l3,
          lineWidth: 1,
          lineDash: 3,
          start: { x: crisp, y: top },
          end: { x: crisp, y: bottom },
        });
      });
    });
  }

  private traces(): Trace[] {
    return this.yAxes.flatMap((el) => el.traces());
  }

  // ticks returns the box of the ticks in the track of the axis, which sit next to the
  // plot.
  private ticks({ tracks, container, plot }: AxisLayoutContext): box.Box | null {
    const track = tracks[this.trackKey];
    if (track == null || track.ticks === 0) return null;
    const { y } = grid.position(this.trackKey, tracks, container);
    const top = this.state.location === "top" ? y + track.size - track.ticks : y;
    return box.construct(
      { x: box.left(plot), y: top },
      { x: box.right(plot), y: top + track.ticks },
    );
  }

  // band returns the box that the band of each break spans.
  private band({ plot, strip }: XAxisLayout): box.Box {
    const clear = axis.BREAK_HEIGHT / 2 + BAND_GAP;
    const atTop = this.state.location === "top";
    return box.construct(
      { x: box.left(plot), y: box.top(plot) - strip + (atTop ? clear : 0) },
      { x: box.right(plot), y: box.bottom(plot) - (atTop ? 0 : clear) },
    );
  }
}

// isHeld returns whether a view keeps its times and values. A pause keeps those of any
// zoomed view.
const isHeld = (view: View | undefined, hold: boolean): boolean =>
  view != null && (view.motion === "stay" || (hold && view.motion !== "home"));

/** @returns the positions of a viewport. */
export const positionOf = (viewport: box.Box): PersistedView => ({
  variant: "position",
  x: box.xBounds(viewport),
  // A box drawn from its top has its y bounds the other way around.
  y: bounds.construct(box.yBounds(viewport)),
});

// place returns coordinates with no spans that place pieces across extent.
const place = (
  pieces: bounds.Bounds[],
  { openBreaks, viewport }: CoordinatesProps,
  extent?: bounds.Bounds,
): Coordinates => {
  const { segments, gaps } = join(pieces, openBreaks);
  return new Coordinates(segments, viewport, undefined, gaps, extent);
};

// remap returns the box across the home view of after that holds the x values of b
// across the home view of before. A view that falls inside a closed gap keeps its
// width, centered on the seam.
const remap = (
  before: Coordinates,
  after: Coordinates,
  b: box.Box,
  view: boolean,
): box.Box => {
  const x = box.xBounds(b);
  const values = before.reverseHomeBounds(x);
  let lower = after.home(values.lower);
  let upper = after.home(values.upper);
  if (view && upper <= lower) {
    const half = bounds.span(x) / 2;
    lower -= half;
    upper += half;
  }
  const { one, two, root } = box.construct(b);
  return { root, one: { x: lower, y: one.y }, two: { x: upper, y: two.y } };
};
