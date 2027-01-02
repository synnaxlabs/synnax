// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Declarations of the exports below name the color schema types of the client.
import type { color as _color, Synnax } from "@synnaxlabs/client";
import { type bounds, box, deep, type destructor, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { AXES, type AxisLayoutContext, BREAKS } from "@/lineplot/aether/axis";
import { place, type Placement, type Tracks, tracksZ } from "@/lineplot/aether/frame";
import {
  openZ,
  type PersistedView,
  persistedViewZ,
} from "@/lineplot/aether/persistedView";
import {
  type BreaksChange,
  breaksChangeZ,
  type BreaksRequest,
  breaksRequestZ,
  type CoordinatesProps,
  pickedBreakZ,
  positionOf,
  XAxis,
  type XAxisLayout,
} from "@/lineplot/aether/XAxis";
import { YAxis } from "@/lineplot/aether/YAxis";
import { measure } from "@/lineplot/measure/aether";
import { range } from "@/lineplot/range/aether";
import { rule } from "@/lineplot/rule/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { status } from "@/status/aether";
import { synnax } from "@/synnax/aether";
import { draw2d } from "@/vis/draw2d";
import { grid } from "@/vis/grid";
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";
import { staleness } from "@/vis/staleness/aether";

export type AxesBounds = Record<string, bounds.Bounds>;

const breakCountsZ = z.object({ open: z.number(), closed: z.number() });
export type BreakCounts = z.infer<typeof breakCountsZ>;

const numericBoundsZ = z.object({ lower: z.number(), upper: z.number() });

export const linePlotStateZ = z.object({
  container: box.box,
  /**
   * The view, in decimal space across the home view at the last reset. The space moves
   * with a view that follows live data, and stays with one that does not.
   */
  viewport: box.box,
  /**
   * Counts the resets of the viewport. After each one, the viewport is a box across the
   * current home view.
   */
  resets: z.number().default(0),
  /**
   * The held view that the last reset opens on, which takes all of the viewport, or
   * null for a viewport across the home view.
   */
  open: openZ,
  /**
   * Names the y bounds that the viewport counts from in a held view. A zoom to the full
   * y range sets a new number, and the old number returns to the old bounds.
   */
  yFrame: z.number().default(0),
  hold: z.boolean().default(false),
  /** Set when x1 shows its gaps at their true width, with no breaks. */
  breaksHidden: z.boolean().default(false),
  /** The lower bounds of the gaps of x1 that show in place of a break. */
  openBreaks: z.array(z.number()).default([]),
  /**
   * The number of open and of closed breaks on x1, which the plot sets. It counts them
   * while they are hidden too.
   */
  breaks: breakCountsZ.default({ open: 0, closed: 0 }),
  /**
   * The tracks of the axes and range strips beside the plot in the last frame that drew
   * the axes, which the plot sets. They lie inside the container.
   */
  tracks: tracksZ.default({}),
  visible: z.boolean().default(true),
  clearOverScan: xy.crudeZ.default(xy.ZERO),
  loading: z.boolean().default(false),
  fetching: z.boolean().default(false),
});

const axesBoundsZ = z.record(z.string(), numericBoundsZ);

/** What a press on the plot can act on: a break of x1, or a range on a strip. */
export const pickedZ = z.discriminatedUnion("variant", [pickedBreakZ, range.pickedZ]);
export type Picked = z.infer<typeof pickedZ>;

export const linePlotMethodsZ = {
  /**
   * Returns, for each x axis, the values that a span of decimal positions across the
   * home view holds.
   */
  getXBounds: z.function({ input: z.tuple([numericBoundsZ]), output: axesBoundsZ }),
  /**
   * Returns, for each x axis, the decimal positions across the home view of a span of
   * values. It is the inverse of getXBounds.
   */
  getXPositions: z.function({ input: z.tuple([numericBoundsZ]), output: axesBoundsZ }),
  /**
   * Returns the open breaks of x1 after a break action, and the boxes of the request
   * mapped so each holds the same values, or null when the action changes nothing. It
   * sets nothing: the caller sets the open breaks and the boxes.
   */
  getBreakChange: z.function({
    input: z.tuple([breaksRequestZ]),
    output: breaksChangeZ.nullable(),
  }),
  /**
   * Returns what a later mount needs to show a viewport of the plot. A view that
   * follows the newest data gives a position, and a held view its times and values.
   */
  getPersistedView: z.function({ input: z.tuple([box.box]), output: persistedViewZ }),
  /** Returns the decimal positions across the home view of the seams of x1. */
  getSeams: z.function({ input: z.tuple([]), output: z.array(z.number()) }),
  /**
   * Returns what the last frame drew on top at a point in canvas pixels, when a press
   * there can act on it, or null.
   */
  pick: z.function({ input: z.tuple([xy.xyZ]), output: pickedZ.nullable() }),
};

interface InternalState {
  handleError: status.ErrorHandler;
  renderCtx: render.GLContext;
  pointer: render.PointerContext;
  stopListeningRestore?: destructor.Destructor;
  stopListeningPointer?: destructor.Destructor;
  client: Synnax | null;
  stopSweeping?: destructor.Destructor;
  // The pointer was over the plot or one of its parts when it last moved.
  pointed?: boolean;
  // The entries of the last frame, which a pick asks.
  entries?: render.Entry<Picked>[];
}

type Children = XAxis | tooltip.Tooltip | measure.Measure;

const RENDER_CANVASES: render.CanvasVariant[] = [
  "overlay2d",
  "upper2d",
  "lower2d",
  "gl",
] as const;
const TOOL_RENDER_CANVASES: render.CanvasVariant[] = ["overlay2d", "upper2d"];

// Only the x axis keyed x1 collapses its gaps: the x axes share one viewport, and a
// break change maps it through one layout.
const isX1 = (a: XAxis): boolean => (a.state.axisKey ?? a.key) === "x1";

// axisProps returns the props that the x axis a lays out with.
const axisProps = <P extends CoordinatesProps>(a: XAxis, props: P): P =>
  isX1(a) ? props : { ...props, breaksHidden: true, open: null };

// The passes of the plot, bottom to top. Raised lines draw over the lines of every
// axis, and the range tooltip over the bands of the breaks.
const PASSES: readonly render.Pass[] = [
  AXES,
  line.LINES,
  line.RAISED_LINES,
  rule.PASS,
  range.STRIPS,
  BREAKS,
  range.TOOLTIP,
  tooltip.MARKS,
  measure.MARKS,
  tooltip.CARDS,
  measure.CARDS,
];

interface Axis {
  element: XAxis;
  layout: XAxisLayout;
}

// Placed is the plot box and tracks that a frame draws in, with its x axes laid out in
// them.
interface Placed extends Placement {
  axes: Axis[];
}

const findByXValue = (axes: Axis[], x: number): line.FindResult[] =>
  axes.flatMap(({ layout }) =>
    layout.yAxes.flatMap(({ element, layout: y }) => element.findByXValue(y, x)),
  );

// findByXDecimal returns the value of each line of axes at a decimal position across
// the plot.
const findByXDecimal = (axes: Axis[], x: number): line.FindResult[] =>
  axes.flatMap(({ layout }) => {
    const value = layout.coordinates.reverse(x);
    return layout.yAxes.flatMap(({ element, layout: y }) =>
      element.findByXValue(y, value),
    );
  });

// findDrawnByXDecimal returns the point each line of axes draws in the frame of its
// layout, or drew in its last frame, whose x is nearest a decimal position across the
// plot.
const findDrawnByXDecimal = (axes: Axis[], x: number): line.FindResult[] =>
  axes.flatMap(({ layout }) => {
    const value = layout.coordinates.reverse(x);
    return layout.yAxes.flatMap(({ element, layout: y }) =>
      element.findDrawnByXValue(y, value),
    );
  });

export class LinePlot
  extends aether.Composite<
    typeof linePlotStateZ,
    InternalState,
    Children,
    typeof linePlotMethodsZ
  >
  implements aether.HandlersFromSchema<typeof linePlotMethodsZ>
{
  static readonly TYPE: string = "LinePlot";

  override schema = linePlotStateZ;
  override methods = linePlotMethodsZ;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.handleError = status.useErrorHandler(ctx);
    this.internal.renderCtx = render.GLContext.use(ctx);
    render.control(ctx, (reason, priority) => {
      if (!this.state.visible) return;
      this.requestRender(reason, priority);
    });
    this.internal.stopListeningRestore?.();
    this.internal.stopListeningRestore = this.internal.renderCtx.onRestore(() => {
      if (this.state.visible) this.requestRender("layout");
    });
    const pointer = render.PointerContext.use(ctx);
    this.internal.pointer = pointer;
    this.internal.stopListeningPointer?.();
    this.internal.stopListeningPointer = pointer.onChange(() => {
      const pointed = pointer.within(this.path);
      // The tools draw again when the pointer leaves, to clear what they drew.
      if (!pointed && this.internal.pointed !== true) return;
      this.internal.pointed = pointed;
      if (this.state.visible) this.requestRender("tool");
    });
    this.internal.client = synnax.use(ctx);
    this.internal.stopSweeping = staleness.useSweep(
      ctx,
      this.internal.stopSweeping,
      () => this.checkLost(),
    );
    if (!this.state.visible) {
      this.internal.renderCtx.loop.remove(this.renderKey);
      this.syncLoading();
      return;
    }
    this.requestRender("layout");
  }

  override afterDelete(ctx: aether.Context): void {
    this.internal.stopListeningRestore?.();
    this.internal.stopListeningPointer?.();
    this.internal.stopSweeping?.();
    render.Context.use(ctx).loop.remove(this.renderKey);
  }

  private get renderKey(): string {
    return `${this.type}-${this.key}`;
  }

  private get axes(): readonly XAxis[] {
    return this.childrenOfType<XAxis>(XAxis.TYPE);
  }

  private get tooltips(): readonly tooltip.Tooltip[] {
    return this.childrenOfType<tooltip.Tooltip>(tooltip.Tooltip.TYPE);
  }

  private get measures(): readonly measure.Measure[] {
    return this.childrenOfType<measure.Measure>(measure.Measure.TYPE);
  }

  private get loading(): boolean {
    return this.axes.some((a) => a.loading);
  }

  private get fetching(): boolean {
    return this.axes.some((a) => a.fetching);
  }

  // Lines record their loading state as they render, so it syncs after a render.
  private syncLoading(): void {
    const { loading, fetching } = this;
    if (loading !== this.state.loading || fetching !== this.state.fetching)
      this.setState((p) => ({ ...p, loading, fetching }));
  }

  // A plot that does not show asks nothing, and keeps what its lines lost before.
  private checkLost(): void {
    if (!this.state.visible) return;
    const now = synnax.now(this.internal.client);
    this.axes.forEach((a) => a.checkLost(now));
  }

  private syncBreaks(x1: Axis | undefined): void {
    const gaps = x1?.layout.gaps ?? [];
    const open = gaps.filter((g) => g.open).length;
    const breaks = { open, closed: gaps.length - open };
    const prev = this.state.breaks;
    if (prev.open === breaks.open && prev.closed === breaks.closed) return;
    this.setState((p) => ({ ...p, breaks }));
  }

  getSeams(): number[] {
    return this.axes.find(isX1)?.coordinates(this.state).seams ?? [];
  }

  pick(point: xy.XY): Picked | null {
    const { entries = [] } = this.internal;
    return render.findHit(PASSES, entries, point)?.pick() ?? null;
  }

  getBreakChange(req: BreaksRequest): BreaksChange | null {
    const x1 = this.axes.find(isX1);
    if (x1 == null) return null;
    return x1.breaks(this.state, req);
  }

  getPersistedView(viewport: box.Box): PersistedView {
    const x1 = this.axes.find(isX1);
    return x1?.persistedView({ ...this.state, viewport }) ?? positionOf(viewport);
  }

  getXBounds(positions: bounds.Bounds): AxesBounds {
    return Object.fromEntries(
      this.axes.map((a) => [
        a.state.axisKey ?? a.key,
        a.coordinates(axisProps(a, this.state)).reverseHomeBounds(positions),
      ]),
    );
  }

  getXPositions(values: bounds.Bounds): AxesBounds {
    return Object.fromEntries(
      this.axes.map((a) => {
        const coordinates = a.coordinates(axisProps(a, this.state));
        const positions = {
          lower: coordinates.home(values.lower),
          upper: coordinates.home(values.upper),
        };
        return [a.state.axisKey ?? a.key, positions];
      }),
    );
  }

  private render(canvases: render.CanvasVariant[]): void {
    const { renderCtx, handleError } = this.internal;
    if (this.deleted || !this.state.visible) return;
    const errors: unknown[] = [];
    const placed = this.placeAxes(canvases, errors);
    const removeGLScissor = renderCtx.scissor(
      placed.plot,
      xy.ZERO,
      canvases.filter((c) => c === "gl"),
    );
    try {
      this.frame(placed, canvases, errors);
      if (errors.length > 0) handleError(errors[0], "Failed to render line plot");
    } finally {
      removeGLScissor();
    }
    this.syncLoading();
  }

  // placeAxes lays out each x axis in the tracks of the last frame. In a frame that
  // draws the axes, it sizes the tracks from that layout. When the tracks change, it
  // lays the axes out again in them, so the plot box and the lines move in this frame.
  private placeAxes(canvases: render.CanvasVariant[], errors: unknown[]): Placed {
    const { tracks, container } = this.state;
    const first = { tracks, plot: grid.visualizationBox(tracks, container) };
    const firstErrors: unknown[] = [];
    const axes = this.layoutAxes(first, canvases, firstErrors);
    if (!canvases.includes(AXES.canvas)) {
      errors.push(...firstErrors);
      // A tool frame lays out the range strips but not the ticks. A strip that changes
      // height, as when it hides or a range arrives, asks for a frame that sizes the
      // tracks.
      const moved = axes.some(({ layout }) =>
        layout.strips.some(({ key, size }) => tracks[key]?.size !== size),
      );
      if (moved) this.requestRender("layout");
      return { ...first, axes };
    }
    const next = this.placeTracks(axes, tracks);
    if (deep.equal(next.tracks, tracks)) {
      errors.push(...firstErrors);
      return { ...first, axes };
    }
    const again = this.layoutAxes(next, canvases, errors);
    // The sizes in the new plot box can move it again, as when a y axis needs wider
    // ticks for the height a new strip leaves. The next frame lays out in them.
    if (!deep.equal(this.placeTracks(again, next.tracks).tracks, next.tracks))
      this.requestRender("layout");
    this.setState((p) => ({ ...p, tracks: next.tracks }));
    return { ...next, axes: again };
  }

  // placeTracks returns the tracks that the axes of a layout and their range strips
  // need, settled against prev.
  private placeTracks(axes: Axis[], prev: Tracks): Placement {
    return place({
      axes: axes.flatMap(({ element, layout }) =>
        [
          element.sizes(layout.axis),
          ...layout.yAxes.map(({ element: y, layout: yl }) => y.sizes(yl.axis)),
        ].filter((s) => s != null),
      ),
      strips: axes.flatMap(({ layout }) => layout.strips),
      container: this.state.container,
      prev,
    });
  }

  private layoutAxes(
    { tracks, plot }: Placement,
    canvases: render.CanvasVariant[],
    errors: unknown[],
  ): Axis[] {
    const ctx: AxisLayoutContext = {
      ...this.state,
      tracks,
      plot,
      region: plot,
      canvases,
      pointer: this.internal.pointer.at(this.path),
    };
    return this.axes.flatMap((element) => {
      try {
        const layout = element.layout(axisProps(element, ctx));
        if (layout.error != null) errors.push(layout.error);
        return [{ element, layout }];
      } catch (e) {
        errors.push(e);
        return [];
      }
    });
  }

  // frame lays out each tool that draws on canvases, gives the hit at the pointer to
  // its element, draws the axes and tools pass by pass, and runs their side effects. It
  // adds each error that it meets to errors.
  private frame(
    { plot, axes }: Placed,
    canvases: render.CanvasVariant[],
    errors: unknown[],
  ): void {
    const { pointer } = this.internal;
    // Elements lay out with the pointer only while it is over the plot itself. A hit
    // also takes it over a child, such as the range strip.
    const at = pointer.at(this.path);
    const x1Axis = axes.find(({ element }) => isX1(element));
    const x1 = x1Axis?.layout;
    const entries: render.Entry<Picked>[] = axes.flatMap(({ element, layout }) => [
      render.entry(element, layout),
      ...layout.children,
    ]);
    this.internal.entries = entries;
    const tools = { region: plot, canvases, pointer: at };
    const addTool = <C extends render.LayoutContext, L>(
      el: render.Element<C, L>,
      toolCtx: C,
    ): void => {
      if (!render.drawsOn(el.passes, canvases)) return;
      try {
        entries.push(render.entry(el, el.layout(toolCtx)));
      } catch (e) {
        errors.push(e);
      }
    };
    this.tooltips.forEach((el) =>
      addTool(el, {
        ...tools,
        findByXDecimal: (x) => findDrawnByXDecimal(axes, x),
        hiddenAt: (x) => (x1 == null ? null : XAxis.hiddenAt(x1.coordinates, x, plot)),
      }),
    );
    this.measures.forEach((el) =>
      addTool(el, {
        ...tools,
        findByXDecimal: (x) => findByXDecimal(axes, x),
        findByXValue: (x) => findByXValue(axes, x),
        // Only the lines of x1 break.
        closedBetween: (a, b) =>
          x1 != null &&
          x1.coordinates.hasSpan(a.key) &&
          x1.coordinates.hasSpan(b.key) &&
          x1.coordinates.closedBetween(a.value.x, b.value.x),
      }),
    );
    const point = pointer.within(this.path) ? pointer.value.position : null;
    if (point != null) render.findHit(PASSES, entries, point);
    errors.push(
      ...render.drawPasses(PASSES, entries, canvases, this.internal.renderCtx),
    );
    entries.forEach((e) => {
      try {
        e.afterDraw();
      } catch (err) {
        errors.push(err);
      }
    });
    this.syncBreaks(x1Axis);
  }

  requestRender(
    reason: render.RenderReason,
    priority: render.Priority = render.priorityOf(reason),
  ): void {
    const { renderCtx: ctx } = this.internal;
    let canvases = RENDER_CANVASES;
    // Tooltips, measures, and other tools render only the canvases above the lines.
    if (reason === "tool") canvases = TOOL_RENDER_CANVASES;
    ctx.loop.set({
      key: this.renderKey,
      render: () => this.render(canvases),
      priority,
      canvases,
      // The axes draw in the overscan, so the request draws there too.
      region: draw2d.applyOverScan(
        this.state.container,
        xy.construct(this.state.clearOverScan),
      ),
      reason,
    });
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [LinePlot.TYPE]: LinePlot,
  [XAxis.TYPE]: XAxis,
  [YAxis.TYPE]: YAxis,
  ...measure.REGISTRY,
  ...rule.REGISTRY,
  ...tooltip.REGISTRY,
};
