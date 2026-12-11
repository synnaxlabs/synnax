// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, box, type destructor, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { AXES, type AxisLayoutContext, BREAKS } from "@/lineplot/aether/axis";
import type { Gap } from "@/lineplot/aether/coordinates";
import {
  type BreaksChange,
  breaksChangeZ,
  type BreaksRequest,
  breaksRequestZ,
  type CoordinatesProps,
  XAxis,
  type XAxisLayout,
} from "@/lineplot/aether/XAxis";
import { YAxis } from "@/lineplot/aether/YAxis";
import { measure } from "@/lineplot/measure/aether";
import { range } from "@/lineplot/range/aether";
import { rule } from "@/lineplot/rule/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { status } from "@/status/aether";
import { canvas } from "@/vis/canvas/aether";
import { grid } from "@/vis/grid";
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

export type AxesBounds = Record<string, bounds.Bounds>;

const breakCountsZ = z.object({ open: z.number(), closed: z.number() });
export type BreakCounts = z.infer<typeof breakCountsZ>;

const numericBoundsZ = z.object({ lower: z.number(), upper: z.number() });

export const linePlotStateZ = z.object({
  container: box.box,
  viewport: box.box,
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
  grid: z.record(z.string(), grid.regionZ),
  visible: z.boolean().default(true),
  clearOverScan: xy.crudeZ.default(xy.ZERO),
  loading: z.boolean().default(false),
  fetching: z.boolean().default(false),
});

const axesBoundsZ = z.record(z.string(), numericBoundsZ);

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
  /** Returns the decimal positions across the home view of the seams of x1. */
  getSeams: z.function({ input: z.tuple([]), output: z.array(z.number()) }),
};

interface InternalState {
  handleError: status.ErrorHandler;
  renderCtx: render.Context;
  pointer: canvas.PointerContext;
  stopListeningRestore?: destructor.Destructor;
  stopListeningPointer?: destructor.Destructor;
  // The pointer was over the plot or one of its parts when it last moved.
  pointed?: boolean;
}

type Children = XAxis | tooltip.Tooltip | measure.Measure;

const RENDER_CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d", "gl"] as const;
const TOOL_RENDER_CANVASES: render.CanvasVariant[] = ["upper2d"];

// Only the x axis keyed x1 collapses its gaps: the x axes share one viewport, and a
// break change maps it through one layout.
const isX1 = (a: XAxis): boolean => (a.state.axisKey ?? a.key) === "x1";

// axisProps returns the props that the x axis a lays out with.
const axisProps = <P extends CoordinatesProps>(a: XAxis, props: P): P =>
  isX1(a) ? props : { ...props, breaksHidden: true };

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
  tooltip.PASS,
  measure.PASS,
];

interface Axis {
  element: XAxis;
  layout: XAxisLayout;
}

// findByXValue returns the value of each line of axes at the x value x.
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

// findDrawnByXDecimal returns the point each line of axes drew in its last frame
// whose x is nearest a decimal position across the plot.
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
    this.internal.renderCtx = render.Context.use(ctx);
    render.control(ctx, (r) => {
      if (!this.state.visible) return;
      this.requestRender("low", r);
    });
    this.internal.stopListeningRestore?.();
    this.internal.stopListeningRestore = this.internal.renderCtx.onRestore(() => {
      if (this.state.visible) this.requestRender("high", "layout");
    });
    const pointer = canvas.PointerContext.use(ctx);
    this.internal.pointer = pointer;
    this.internal.stopListeningPointer?.();
    this.internal.stopListeningPointer = pointer.onChange(() => {
      const pointed = pointer.within(this.path);
      // The tools draw again when the pointer leaves, to clear what they drew.
      if (!pointed && this.internal.pointed !== true) return;
      this.internal.pointed = pointed;
      if (this.state.visible) this.requestRender("low", "tool");
    });
    if (!this.state.visible && !this.prevState.visible) return;
    this.requestRender("high", "layout");
  }

  override afterDelete(ctx: aether.Context): void {
    this.internal.stopListeningRestore?.();
    this.internal.stopListeningPointer?.();
    this.internal.renderCtx = render.Context.use(ctx);
    this.requestRender("high", "layout");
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

  private syncBreaks(gaps: readonly Gap[]): void {
    const open = gaps.filter((g) => g.open).length;
    const breaks = { open, closed: gaps.length - open };
    const prev = this.state.breaks;
    if (prev.open !== breaks.open || prev.closed !== breaks.closed)
      this.setState((p) => ({ ...p, breaks }));
  }

  getSeams(): number[] {
    return this.axes.find(isX1)?.coordinates(this.state).seams ?? [];
  }

  getBreakChange(req: BreaksRequest): BreaksChange | null {
    const x1 = this.axes.find(isX1);
    if (x1 == null) return null;
    return x1.breaks(this.state, req, this.calculatePlot());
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

  private calculatePlot(): box.Box {
    return grid.visualizationBox(this.state.grid, this.state.container);
  }

  private render(canvases: render.CanvasVariant[]): render.Cleanup | undefined {
    const { renderCtx, handleError } = this.internal;
    if (this.deleted) return;
    if (!this.state.visible) {
      this.syncLoading();
      return ({ canvases }) =>
        renderCtx.erase(this.state.container, this.state.clearOverScan, ...canvases);
    }

    const plot = this.calculatePlot();
    const os = xy.construct(this.state.clearOverScan);

    const removeCanvasScissor = renderCtx.scissor(
      this.state.container,
      os,
      canvases.filter((c) => c !== "gl"),
    );
    const removeGLScissor = renderCtx.scissor(
      plot,
      xy.ZERO,
      canvases.filter((c) => c === "gl"),
    );

    try {
      const err = this.frame(plot, canvases);
      if (err != null) handleError(err, "Failed to render line plot");
    } finally {
      removeCanvasScissor();
      removeGLScissor();
    }
    this.syncLoading();
    const eraseRegion = box.copy(this.state.container);

    return ({ canvases }) =>
      renderCtx.erase(eraseRegion, this.state.clearOverScan, ...canvases);
  }

  // frame lays out each x axis and tool that draws on canvases, gives the hit at the
  // pointer to its element, draws them pass by pass, and runs their side effects.
  // @returns the first error that a layout or a draw met, or null.
  private frame(plot: box.Box, canvases: render.CanvasVariant[]): unknown {
    const { pointer } = this.internal;
    // Elements lay out with the pointer only while it is over the plot itself. A hit
    // also takes it over a child, such as the range strip.
    const at = pointer.at(this.path);
    const ctx: AxisLayoutContext = {
      ...this.state,
      plot,
      region: plot,
      canvases,
      pointer: at,
    };
    const errors: unknown[] = [];
    const axes = this.axes.flatMap((element) => {
      try {
        const layout = element.layout(axisProps(element, ctx));
        if (layout.error != null) errors.push(layout.error);
        return [{ element, layout }];
      } catch (e) {
        errors.push(e);
        return [];
      }
    });
    const x1 = axes.find(({ element }) => isX1(element))?.layout;
    const entries = axes.flatMap(({ element, layout }) => [
      render.entry(element, layout),
      ...layout.children,
    ]);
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
    errors.push(...render.drawPasses(PASSES, entries, canvases));
    entries.forEach((e) => {
      try {
        e.afterDraw();
      } catch (err) {
        errors.push(err);
      }
    });
    this.syncBreaks(x1?.gaps ?? []);
    return errors[0] ?? null;
  }

  requestRender(priority: render.Priority, reason: render.RenderReason): void {
    const { renderCtx: ctx } = this.internal;
    let canvases = RENDER_CANVASES;
    // Tooltips, measures, and other tools render only the upper2d canvas.
    if (reason === "tool") canvases = TOOL_RENDER_CANVASES;
    ctx.loop.set({
      key: `${this.type}-${this.key}`,
      render: () => this.render(canvases),
      priority,
      canvases,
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
