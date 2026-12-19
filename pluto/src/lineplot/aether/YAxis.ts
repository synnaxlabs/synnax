// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, box, direction, location, scale } from "@synnaxlabs/x";

import {
  AXES,
  type AxisLayoutContext,
  BaseAxis,
  baseAxisStateZ,
  type SegmentSnapshot,
} from "@/lineplot/aether/axis";
import type { Coordinates, Trace } from "@/lineplot/aether/coordinates";
import { rule } from "@/lineplot/rule/aether";
import { axis } from "@/vis/axis";
import { line } from "@/vis/line/aether";
import { render } from "@/vis/render";

export const yAxisStateZ = baseAxisStateZ.extend({
  location: location.xZ.default("left"),
});

export interface YAxisLayoutContext extends AxisLayoutContext {
  /** The coordinates of the parent x axis. Y bounds cover only samples inside them. */
  coordinates: Coordinates;
}

/** What a y axis draws in a frame. */
export interface YAxisLayout {
  coordinates: Coordinates;
  plot: box.Box;
  /** Maps the values of the axis to decimal positions across the viewport. */
  scale: scale.Transform;
  /** The ticks of the axis, or null when the frame does not draw them. */
  axis: axis.Layout | null;
  /** The lines and the rules of the axis, in that order. */
  children: render.Entry<never>[];
  /** The layout of each line in children, by key. */
  lines: Map<string, line.Layout>;
  /** The first error that the bounds of the axis or a child met. */
  error: Error | null;
  /**
   * The bounds for a hold, or null to keep the last. `afterDraw` keeps them only
   * when the frame drew the ticks.
   */
  segmentSnapshot: SegmentSnapshot | null;
}

type Children = line.Line | rule.Rule;

const INVALID_SIZE_THRESHOLD = 2; // px;

// A plot box that is too small or negative has no area to render lines in.
const invalidArea = (region: box.Box): boolean =>
  box.signedWidth(region) < INVALID_SIZE_THRESHOLD ||
  box.signedHeight(region) < INVALID_SIZE_THRESHOLD;

// lineProps returns the props of the line of key, which draws with the scale of its
// segment.
const lineProps = (
  { coordinates, plot, scale: yScale }: YAxisLayout,
  key: string,
): line.LineProps => ({
  region: plot,
  dataToDecimalScale: new scale.XY(coordinates.segment(key).scale, yScale),
  span: coordinates.span(key),
});

const PASSES = [AXES];

export class YAxis
  extends BaseAxis<typeof baseAxisStateZ, Children>
  implements render.Element<YAxisLayoutContext, YAxisLayout>
{
  static readonly TYPE = "YAxis";
  override schema = baseAxisStateZ;
  readonly passes = PASSES;

  /** @returns the window of each visible line. */
  traces(): Trace[] {
    return this.visibleLines.map((el) => ({
      ...el.xBounds(),
      key: el.key,
      group: el.state.group,
    }));
  }

  bounds(hold: boolean, coordinates: Coordinates): bounds.Bounds {
    const [bound, err] = this.iBounds(hold, () => this.dataBounds(coordinates));
    if (err != null) throw err;
    return bound;
  }

  /**
   * Lays out the ticks of the axis, and each line and rule that draws in the frame of
   * ctx. An error does not stop the layout, so the axis still shows.
   */
  layout(ctx: YAxisLayoutContext): YAxisLayout {
    const { coordinates, plot, container, canvases } = ctx;
    const [dataToDecimalScale, boundsErr, segmentSnapshot] =
      this.dataToDecimalScale(ctx);
    // The y-axis is inverted in decimal space.
    const decimalToDataScale = dataToDecimalScale.invert().reverse();
    const layout: YAxisLayout = {
      coordinates,
      plot,
      scale: dataToDecimalScale,
      axis: this.layoutAxis(ctx, decimalToDataScale),
      children: [],
      lines: new Map(),
      error: boundsErr,
      segmentSnapshot,
    };
    const add = <C extends render.LayoutContext, L>(
      el: render.Element<C, L>,
      childCtx: C,
    ): L | null => {
      if (!render.drawsOn(el.passes, canvases)) return null;
      try {
        const childLayout = el.layout(childCtx);
        layout.children.push(render.entry(el, childLayout));
        return childLayout;
      } catch (e) {
        layout.error ??= e as Error;
        return null;
      }
    };
    if (!invalidArea(plot))
      this.lines.forEach((el) => {
        const lineLayout = add(el, { ...ctx, ...lineProps(layout, el.key) });
        if (lineLayout != null) layout.lines.set(el.key, lineLayout);
      });
    const { location } = this.state;
    this.rules.forEach((el) =>
      add(el, { ...ctx, container, plot, decimalToDataScale, location }),
    );
    return layout;
  }

  draw(layout: YAxisLayout): void {
    this.drawAxis(layout.axis);
  }

  findByXValue(layout: YAxisLayout, target: number): line.FindResult[] {
    return this.lines.map((el) => ({
      ...el.findByXValue(lineProps(layout, el.key), target),
      units: this.state.label,
    }));
  }

  /**
   * @returns the point each line draws whose x is nearest target: in the frame of
   * layout when the line lays out in it, else in its last frame.
   */
  findDrawnByXValue(layout: YAxisLayout, target: number): line.FindResult[] {
    return this.lines.map((el) => ({
      ...el.findDrawnByXValue(
        lineProps(layout, el.key),
        target,
        layout.lines.get(el.key),
      ),
      units: this.state.label,
    }));
  }

  // dataToDecimalScale returns the scale from the axis values to decimal positions
  // across the viewport, with the error that the bounds of the axis met and the
  // snapshot of the bounds for a hold.
  private dataToDecimalScale({
    hold,
    coordinates,
    viewport,
    plot,
  }: YAxisLayoutContext): [scale.Transform, Error | null, SegmentSnapshot | null] {
    const [b, err, snapshot] = this.iBounds(hold, () => this.dataBounds(coordinates));
    const dir = direction.swap(direction.construct(this.state.location));
    // The snapshot keeps the rounded bounds, so a hold does not round them again for a
    // new plot size.
    const held = hold && this.internal.segmentSnapshot != null;
    const rounded = held ? b : this.roundToTicks(b, box.height(plot));
    return [
      scale.Transform.scale<number>(rounded)
        .scale(1)
        .translate(-box.root(viewport)[dir])
        .magnify(1 / box.dim(viewport, dir)),
      err,
      snapshot == null ? null : { ...snapshot, segments: [rounded] },
    ];
  }

  // roundToTicks moves each automatic end of b on a linear axis out to a tick of an
  // axis of size pixels.
  private roundToTicks(b: bounds.Bounds, size: number): bounds.Bounds {
    const { type, tickSpacing, manualBounds, bounds: manual } = this.state;
    if (type !== "linear") return b;
    const nice = axis.niceBounds(b, size, tickSpacing);
    return {
      lower: manualBounds.lower && manual != null ? b.lower : nice.lower,
      upper: manualBounds.upper && manual != null ? b.upper : nice.upper,
    };
  }

  get loading(): boolean {
    return this.lines.some((el) => el.loading);
  }

  get fetching(): boolean {
    return this.lines.some((el) => el.fetching);
  }

  // dataBounds returns the y bounds of each visible line over its span inside the
  // bounds of the x axis. A line with no time there gives none.
  private dataBounds(coordinates: Coordinates): line.DataBounds[] {
    return this.visibleLines.flatMap((el) => {
      const window = bounds.intersection([
        coordinates.span(el.key),
        coordinates.bounds,
      ]);
      return window.lower < window.upper ? [el.yBounds(window)] : [];
    });
  }

  private get lines(): readonly line.Line[] {
    return this.childrenOfType(line.Line.TYPE);
  }

  private get visibleLines(): readonly line.Line[] {
    return this.lines.filter((el) => el.state.visible);
  }

  private get rules(): readonly rule.Rule[] {
    return this.childrenOfType(rule.Rule.TYPE);
  }
}
