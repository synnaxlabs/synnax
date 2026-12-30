// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme as baseTheme } from "@synnaxlabs/lyra/theme";
import {
  bounds,
  type box,
  deep,
  direction,
  type scale,
  TimeSpan,
  TimeStamp,
  unit,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { collapse } from "@/lineplot/aether/coordinates";
import { type Axis, labelSize, type Tracks } from "@/lineplot/aether/frame";
import type { HeldView, HeldY } from "@/lineplot/aether/persistedView";
import type { View } from "@/lineplot/aether/view";
import { text } from "@/text/aether";
import { theming } from "@/theming/aether";
import { axis } from "@/vis/axis";
import { grid } from "@/vis/grid";
import type { line } from "@/vis/line/aether";
import { convert } from "@/vis/line/aether/convert";
import { render } from "@/vis/render";

export const baseAxisStateZ = axis.axisStateZ
  .extend({
    axisKey: z.string().optional(),
    bounds: bounds.boundsZ().optional(),
    manualBounds: z
      .object({
        lower: z.boolean().default(false),
        upper: z.boolean().default(false),
      })
      .prefault({}),
    autoBoundPadding: z.number().optional(),
    label: z.string().default(""),
    /** The unit of the axis and its bounds. Empty when nobody knows it. */
    units: z.string().default(""),
    /** What the page shows for the lines that do not draw in the unit of the axis. */
    otherUnits: z.array(z.string()).default([]),
    /** How the label draws beside the plot, to measure it. */
    labelLook: text.lookZ.default(text.UNLOADED),
    /** The direction the label text runs in. It runs along the axis when unset. */
    labelDirection: direction.directionZ.optional(),
  })
  .partial({ color: true, font: true, gridColor: true });

const EMPTY_LINEAR_BOUNDS = bounds.DECIMAL;

// Computed per call so an empty time axis tracks the present instead of app start.
const emptyBounds = (type: axis.TickType): bounds.Bounds => {
  if (type === "linear") return EMPTY_LINEAR_BOUNDS;
  if (type === "relative")
    return { lower: 0, upper: Number(TimeSpan.MINUTE.valueOf()) };
  const now = TimeStamp.now();
  return {
    lower: Number(now.valueOf()),
    upper: Number(now.add(TimeSpan.HOUR).valueOf()),
  };
};

/** The plot state that lays out an axis. */
export interface AxisProps {
  /** The tracks beside the plot that this frame lays out with. */
  tracks: Tracks;
  plot: box.Box;
  viewport: box.Box;
  /** Counts the resets of the viewport to a box across the current home view. */
  resets: number;
  /** The held view that the plot opens on at the last reset, or null. */
  open: HeldView | null;
  /** Names the bounds of the y axes that the viewport counts from in a held view. */
  yFrame: number;
  container: box.Box;
  hold: boolean;
  /** Set when a time axis shows its gaps at their true width, with no breaks. */
  breaksHidden: boolean;
  /** The lower bounds of the gaps that show their values in place of a break. */
  openBreaks: number[];
}

export interface AxisLayoutContext extends render.LayoutContext, AxisProps {}

/** The pass of the axes, their ticks, and the grid. */
export const AXES: render.Pass = { key: "axes", canvas: "lower2d" };
/** The pass of the bands over the breaks of the x axes. */
export const BREAKS: render.Pass = { key: "breaks", canvas: "upper2d" };

/** @returns the newest sample of the bounds with an edge, or undefined if none. */
export const newestSample = (b: line.DataBounds[]): number | undefined => {
  const edges = b
    .filter((d) => d.edge != null && bounds.isFinite(d.bounds))
    .map((d) => d.bounds.upper);
  return edges.length === 0 ? undefined : Math.max(...edges);
};

/**
 * @returns b with each finite bound that has an edge moved to end at the newest sample
 * of them all, so a line whose samples stopped does not stretch the axis.
 */
export const align = <B extends line.DataBounds>(b: B[]): B[] => {
  const newest = newestSample(b);
  if (newest == null) return b;
  return b.map((d) => {
    const { lower, upper } = d.bounds;
    if (!bounds.isFinite(d.bounds) || d.edge == null) return d;
    if (d.edge === "rolling")
      return { ...d, bounds: { lower: lower + newest - upper, upper: newest } };
    return { ...d, bounds: { lower, upper: newest } };
  });
};

const autoBounds = (
  b: line.DataBounds[],
  padding: number = 0.1,
  type: axis.TickType,
): bounds.Bounds => {
  const m = bounds.union(
    align(b)
      .filter((d) => bounds.isFinite(d.bounds))
      .map((d) => d.bounds),
  );
  if (!bounds.isFinite(m)) return emptyBounds(type);
  const { lower, upper } = m;
  if (upper === lower) return { lower: lower - 1, upper: upper + 1 };
  const _padding = (upper - lower) * padding;
  return { lower: lower - _padding, upper: upper + _padding };
};

/**
 * @returns the bounds b in the unit to, or null when from does not convert to it. An
 * axis that gets its unit or loses it keeps its numbers.
 */
export const inUnits = (
  b: bounds.Bounds,
  from: string,
  to: string,
): bounds.Bounds | null => {
  if (from === to || from === "" || to === "") return b;
  const conversion = unit.Conversion.between(from, to);
  return conversion == null ? null : convert.bounds(b, conversion);
};

/** The segments of an axis that a hold keeps. */
export interface SegmentSnapshot {
  segments: bounds.Bounds[];
  /** True when the segments were cut with the gaps between them collapsed. */
  collapsed: boolean;
  /** The unit of the segments. */
  units: string;
}

/** The bounds that a y axis keeps between frames, since the reset they count from. */
export interface KeptY {
  resets: number;
  /** The bounds of the last frame, or null when a held view set them. */
  drawn: HeldY | null;
  /** The bounds of each y frame of a held view. */
  frames: ReadonlyMap<number, HeldY>;
  /** Set when the axis fits its data in a held view that has no bounds for it. */
  fits: boolean;
}

interface InternalState {
  render: render.Context;
  theme: baseTheme.Theme;
  base: axis.Axis;
  // A hold keeps the segments of the last frame, so the plot draws in the same place
  // while the data changes.
  segmentSnapshot?: SegmentSnapshot;
  // The view of an x axis with live data in the last frame.
  view?: View;
  // The bounds of a y axis, for the views that hold them.
  kept?: KeptY;
  // The size of the label across the axis, kept with the label, theme, font, and
  // direction that it was measured for. A font load sets a new theme with the same font
  // string, so the theme keys the size too.
  label?: {
    label: string;
    theme: baseTheme.Theme;
    font: string;
    direction: direction.Direction;
    size: number;
  };
}

const DEFAULT_X_BOUND_PADDING = 0.01;
const DEFAULT_Y_BOUND_PADDING = 0.1;

export abstract class BaseAxis<
  S extends typeof baseAxisStateZ,
  C extends aether.Component = aether.Component,
> extends aether.Composite<S, InternalState, C> {
  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    const { location } = this.state;
    i.render = render.Context.use(ctx);
    // A held view in one tick type means nothing in another.
    if (this.state.type !== this.prevState.type) {
      i.segmentSnapshot = undefined;
      i.view = undefined;
    } else if (
      i.view != null &&
      !(
        deep.equal(this.state.bounds, this.prevState.bounds) &&
        deep.equal(this.state.manualBounds, this.prevState.manualBounds)
      )
    )
      i.view = { ...i.view, stale: true };
    const theme = theming.use(ctx);
    i.theme = theme;
    i.base = axis.newCanvas(location, i.render, {
      color: theme.colors.gray.l10,
      font: baseTheme.fontString(theme, { level: "small", variant: "numeric" }),
      gridColor: theme.colors.gray.l1,
      ...this.state,
    });
    render.request(ctx, "layout");
  }

  override afterDelete(ctx: aether.Context): void {
    render.request(ctx, "layout");
  }

  /** The key of the axis's track beside the plot. */
  get trackKey(): string {
    return `${this.type}-${this.key}`;
  }

  // layoutAxis returns the layout of the ticks of the axis, or null when the frame
  // does not draw the lower 2D canvas.
  protected layoutAxis(
    ctx: AxisLayoutContext,
    decimalToDataScale: scale.Transform,
    segments?: axis.TickSegment[],
    openBreaks?: number[],
  ): axis.Layout | null {
    if (!ctx.canvases.includes(AXES.canvas)) return null;
    const { tracks, container } = ctx;
    const key = this.trackKey;
    return this.internal.base.layout({
      ...ctx,
      position: grid.position(key, tracks, container),
      decimalToDataScale,
      segments,
      openBreaks,
      size: tracks[key]?.size ?? 0,
    });
  }

  /**
   * @returns the sizes that the axis takes beside the plot for the ticks of layout, or
   * null when the frame lays out no ticks.
   */
  sizes(layout: axis.Layout | null): Axis | null {
    if (layout == null) return null;
    const { location } = this.state;
    return {
      key: this.trackKey,
      loc: location,
      ticks: layout.size,
      label: this.measureLabel(),
    };
  }

  // measureLabel returns the size of the label across the axis, in the font that main
  // draws the label in.
  private measureLabel(): number {
    const { internal: i } = this;
    const { labelLook, location } = this.state;
    const { units, otherUnits } = this.state;
    const label = `${this.state.label} ${[units, ...otherUnits].join(", ")}`.trim();
    const dir = direction.swap(location);
    const labelDirection = this.state.labelDirection ?? dir;
    const { size: fontSize, weight } = labelLook;
    const font = baseTheme.fontString(i.theme, { size: fontSize, weight });
    const prev = i.label;
    if (
      prev?.label === label &&
      prev.theme === i.theme &&
      prev.font === font &&
      prev.direction === labelDirection
    )
      return prev.size;
    const dims = i.render.text.dimensions(label, font);
    const size = labelSize(dir, dims, labelDirection);
    i.label = { label, theme: i.theme, font, direction: labelDirection, size };
    return size;
  }

  protected drawAxis(layout: axis.Layout | null): void {
    if (layout != null) this.internal.base.draw(layout);
  }

  /**
   * Keeps the segments of layout for a later hold when its frame drew the ticks. A
   * frame of the tools alone draws neither the ticks nor the lines.
   */
  afterDraw({
    axis: ticks,
    segmentSnapshot,
  }: {
    axis: axis.Layout | null;
    segmentSnapshot: SegmentSnapshot | null;
  }): void {
    if (ticks != null && segmentSnapshot != null)
      this.internal.segmentSnapshot = segmentSnapshot;
  }

  protected iBounds(
    hold: boolean,
    fetchDataBounds: () => line.DataBounds[],
  ): [bounds.Bounds, Error | null, SegmentSnapshot | null] {
    const [segments, err, snapshot] = this.iSegments(hold, fetchDataBounds, false);
    return [segments[0], err, snapshot];
  }

  // iSegments returns the segments of the axis with the error that its data bounds met,
  // and the snapshot that a frame which draws them keeps for a hold, or null. With
  // collapsed false it returns one segment. Manual bounds clip the outer segments.
  protected iSegments(
    hold: boolean,
    fetchDataBounds: () => line.DataBounds[],
    collapsed: boolean,
  ): [bounds.Bounds[], Error | null, SegmentSnapshot | null] {
    // A snapshot cut with its gaps collapsed means nothing with them shown.
    const { manualBounds, bounds: manual, type, units } = this.state;
    const snapshot = this.internal.segmentSnapshot;
    if (hold && snapshot?.collapsed === collapsed) {
      const held = snapshot.segments
        .map((s) => inUnits(s, snapshot.units, units))
        .filter((s) => s != null);
      const next = { segments: held, collapsed, units };
      if (held.length > 0) return [held, null, snapshot.units === units ? null : next];
    }
    const autoLower = !manualBounds.lower || manual == null;
    const autoUpper = !manualBounds.upper || manual == null;
    if (!collapsed && !autoLower && !autoUpper)
      return [[manual], null, { segments: [manual], collapsed, units }];
    let clipped: bounds.Bounds[];
    let err: Error | null = null;
    let loading = false;
    try {
      const dataBounds = fetchDataBounds();
      loading = dataBounds.some((b) => b.loading);
      clipped = this.segments(dataBounds, collapsed);
    } catch (err_) {
      clipped = this.clipToManual([emptyBounds(type)]);
      err = err_ as Error;
    }
    // A hold keeps segments of loaded data, never of data still loading.
    return [clipped, err, loading ? null : { segments: clipped, collapsed, units }];
  }

  /** @returns the segments of dataBounds on the axis, clipped to its manual bounds. */
  protected segments(
    dataBounds: line.DataBounds[],
    collapsed: boolean,
  ): bounds.Bounds[] {
    const { location, type } = this.state;
    let { autoBoundPadding } = this.state;
    if (autoBoundPadding == null)
      autoBoundPadding =
        direction.swap(location) === "x"
          ? DEFAULT_X_BOUND_PADDING
          : DEFAULT_Y_BOUND_PADDING;
    const auto = collapsed
      ? collapse(align(dataBounds), autoBoundPadding)
      : [autoBounds(dataBounds, autoBoundPadding, type)];
    return this.clipToManual(auto.length === 0 ? [emptyBounds(type)] : auto);
  }

  private clipToManual(segments: bounds.Bounds[]): bounds.Bounds[] {
    const { manualBounds, bounds: manual } = this.state;
    return clip(
      segments,
      manualBounds.lower ? manual?.lower : undefined,
      manualBounds.upper ? manual?.upper : undefined,
    );
  }
}

// clip drops the segments wholly outside lower and upper, and moves the outer edges to
// them. A bound in a gap moves to the nearest segment it keeps, as the gap collapses. A
// window of two bounds that holds no segment stays as set. With one bound and no
// segment inside, the axis runs from that bound for the span of the nearest segment.
const clip = (
  segments: bounds.Bounds[],
  lower?: number,
  upper?: number,
): bounds.Bounds[] => {
  if (
    lower != null &&
    upper != null &&
    !segments.some((b) => b.upper > lower && b.lower < upper)
  )
    return [{ lower, upper }];
  let s = segments;
  if (lower != null) {
    const inside = s.filter((b) => b.upper > lower);
    if (inside.length === 0)
      s = [{ lower, upper: lower + bounds.span(s[s.length - 1]) }];
    else {
      const edge = inside.length < s.length ? Math.max(lower, inside[0].lower) : lower;
      s = [{ ...inside[0], lower: edge }, ...inside.slice(1)];
    }
  }
  if (upper != null) {
    const inside = s.filter((b) => b.lower < upper);
    if (inside.length === 0) s = [{ lower: upper - bounds.span(s[0]), upper }];
    else {
      const last = inside[inside.length - 1];
      const edge = inside.length < s.length ? Math.min(upper, last.upper) : upper;
      s = [...inside.slice(0, -1), { ...last, upper: edge }];
    }
  }
  return s;
};
