// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, box, direction, location, scale, type TimeStamp } from "@synnaxlabs/x";

import {
  AXES,
  type AxisLayoutContext,
  BaseAxis,
  baseAxisStateZ,
  inUnits,
  type KeptY,
  type SegmentSnapshot,
} from "@/lineplot/aether/axis";
import type { Coordinates, Trace } from "@/lineplot/aether/coordinates";
import type { HeldY } from "@/lineplot/aether/persistedView";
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
  /** Set while the view keeps its times, so the axis keeps its bounds too. */
  held: boolean;
  /** Set when the view of the last frame was held. */
  wasHeld: boolean;
}

/** The plot state that sets the values of a y axis in a held view. */
export type HeldProps = Pick<
  YAxisLayoutContext,
  "viewport" | "resets" | "open" | "yFrame"
>;

// Fit is the bounds that the viewport counts from in a frame, with what the axis keeps
// of them once the frame draws.
interface Fit {
  bounds: bounds.Bounds;
  error: Error | null;
  segmentSnapshot: SegmentSnapshot | null;
  kept: KeptY;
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
  /** The bounds that `afterDraw` keeps, on the same condition. */
  kept: KeptY;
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

// lineKeys returns the keys of the stored lines that lines draw. A line draws once for
// each range, in one group.
const lineKeys = (lines: readonly line.Line[]): string[] => [
  ...new Set(lines.map(({ key, state: s }) => s.group ?? s.tooltipGroup ?? key)),
];

// isOf returns whether y holds for lines, which can mount one by one after their axis.
const isOf = (y: HeldY, lines: readonly line.Line[]): boolean =>
  lineKeys(lines).every((key) => y.lines.includes(key));

const isLoaded = (data: line.DataBounds[]): boolean =>
  data.some((d) => bounds.isFinite(d.bounds)) && !data.some((d) => d.loading);

// withFrame returns frames with y as the frame of key, or with none for null.
const withFrame = (
  frames: KeptY["frames"],
  key: number,
  y: HeldY | null,
): KeptY["frames"] => {
  if (y == null && !frames.has(key)) return frames;
  const next = new Map(frames);
  if (y == null) next.delete(key);
  else next.set(key, y);
  return next;
};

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
    const [bound, err] = this.iBounds(hold, () =>
      this.dataBounds(coordinates, coordinates.bounds),
    );
    if (err != null) throw err;
    return bound;
  }

  /**
   * Lays out the ticks of the axis, and each line and rule that draws in the frame of
   * ctx. An error does not stop the layout, so the axis still shows.
   */
  layout(ctx: YAxisLayoutContext): YAxisLayout {
    const { coordinates, plot, container, canvases } = ctx;
    const { error, segmentSnapshot, kept, ...fit } = this.fit(ctx);
    const dataToDecimalScale = this.dataToDecimalScale(fit.bounds, ctx.viewport);
    // The y-axis is inverted in decimal space.
    const decimalToDataScale = dataToDecimalScale.invert().reverse();
    const layout: YAxisLayout = {
      coordinates,
      plot,
      scale: dataToDecimalScale,
      axis: this.layoutAxis(ctx, decimalToDataScale),
      children: [],
      lines: new Map(),
      error,
      segmentSnapshot,
      kept,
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

  /** Keeps the bounds of layout when its frame drew the ticks, as BaseAxis does. */
  override afterDraw(layout: YAxisLayout): void {
    super.afterDraw(layout);
    if (layout.axis != null) this.internal.kept = layout.kept;
  }

  /** The key that names the axis on its x axis, on each mount. */
  get axisKey(): string {
    return this.state.axisKey ?? this.key;
  }

  /**
   * @returns the values that the axis shows in the viewport of a held view, or null
   * before its data loads.
   */
  heldValues(props: HeldProps): HeldY | null {
    const { drawn, frames } = this.kept(props);
    const { lines } = this;
    const frame = [frames.get(props.yFrame), drawn]
      .map((y) => this.inOwnUnits(y))
      .find((y) => y != null && isOf(y, lines));
    if (frame == null) return null;
    const { lower, upper } = bounds.construct(box.yBounds(props.viewport));
    const span = bounds.span(frame);
    return {
      lower: frame.lower + lower * span,
      upper: frame.lower + upper * span,
      lines: frame.lines,
      units: frame.units,
    };
  }

  draw(layout: YAxisLayout): void {
    this.drawAxis(layout.axis);
  }

  findByXValue(layout: YAxisLayout, target: number): line.FindResult[] {
    return this.lines.map((el) => ({
      ...el.findByXValue(lineProps(layout, el.key), target),
      axisLabel: this.state.label,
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
      axisLabel: this.state.label,
    }));
  }

  // dataToDecimalScale returns the scale from the axis values to decimal positions
  // across the viewport, which counts from b.
  private dataToDecimalScale(b: bounds.Bounds, viewport: box.Box): scale.Transform {
    const dir = direction.swap(direction.construct(this.state.location));
    return scale.Transform.scale<number>(b)
      .scale(1)
      .translate(-box.root(viewport)[dir])
      .magnify(1 / box.dim(viewport, dir));
  }

  // inOwnUnits returns the values y in the unit of the axis, or null when they mean
  // nothing in it. They keep their own unit until the axis has one.
  private inOwnUnits(y: HeldY | null | undefined): HeldY | null {
    const { units } = this.state;
    if (y == null || units === "" || y.units === units) return y ?? null;
    const b = inUnits(y, y.units, units);
    return b == null ? null : { ...y, lower: b.lower, upper: b.upper, units };
  }

  // kept returns the bounds that the axis keeps since the last reset, which start as
  // the values that the reset opens on. added is set for an axis that joins a held
  // view.
  private kept({ resets, open, yFrame }: HeldProps, added: boolean = false): KeptY {
    const { kept } = this.internal;
    if (kept?.resets === resets) return kept;
    const values = open?.y[this.axisKey];
    const frames = new Map(values == null ? [] : [[yFrame, values]]);
    return { resets, drawn: null, frames, fits: open != null || added };
  }

  // fit returns the bounds that the viewport counts from. A held view keeps those that
  // the user last saw, or the values it opens on. Any other view takes the normal
  // bounds of the axis.
  private fit(ctx: YAxisLayoutContext): Fit {
    const { hold, coordinates, held, wasHeld, yFrame, viewport, plot } = ctx;
    const { lines } = this;
    const prev = this.kept(ctx, wasHeld && this.internal.kept == null);
    const { frames, fits } = prev;
    const drawn = this.inOwnUnits(prev.drawn);
    const stored = frames.get(yFrame);
    const frame = this.inOwnUnits(stored);
    // keep returns what the axis keeps of the bounds b that a frame draws. Bounds of
    // data that still loads are not final, so the axis keeps the last ones.
    const keep = (b: bounds.Bounds, loaded: boolean): KeptY => {
      const { lower, upper } = b;
      const y = { lower, upper, lines: lineKeys(lines), units: this.state.units };
      if (!held)
        return {
          ...prev,
          drawn: loaded ? y : drawn,
          frames: withFrame(frames, yFrame, null),
        };
      if (!loaded) return prev;
      return { ...prev, drawn: null, frames: withFrame(frames, yFrame, y) };
    };
    let loaded = true;
    // normalIn returns the normal bounds of the data at the times shown, rounded to
    // ticks, with the error that reading them met.
    const normalIn = (
      shown: bounds.Bounds,
      hold: boolean,
    ): [bounds.Bounds, Error | null, SegmentSnapshot | null] => {
      const [b, error, snapshot] = this.iBounds(hold, () => {
        const data = this.dataBounds(coordinates, shown);
        loaded = isLoaded(data);
        return data;
      });
      // The snapshot keeps the rounded bounds, so a hold does not round them again for
      // a new plot size.
      if (hold && this.internal.segmentSnapshot != null) return [b, error, snapshot];
      const rounded = this.roundToTicks(b, box.height(plot));
      return [
        rounded,
        error,
        snapshot == null ? null : { ...snapshot, segments: [rounded] },
      ];
    };
    const still = { error: null, segmentSnapshot: null };
    if (held) {
      if (frame != null && isOf(frame, lines))
        return {
          ...still,
          bounds: frame,
          kept:
            frame === stored
              ? prev
              : { ...prev, frames: withFrame(frames, yFrame, frame) },
        };
      if (frame == null && drawn != null && isOf(drawn, lines))
        return { ...still, bounds: drawn, kept: keep(drawn, true) };
      if (stored != null || fits) {
        // The normal bounds of the data at the times in view fill the viewport.
        const shown = bounds.construct(coordinates.reverse(0), coordinates.reverse(1));
        const [normal, error] = normalIn(shown, false);
        const y = bounds.construct(box.yBounds(viewport));
        const span = bounds.span(normal) / bounds.span(y);
        const lower = normal.lower - y.lower * span;
        const b = { lower, upper: lower + span };
        return {
          bounds: b,
          error,
          segmentSnapshot: null,
          kept: keep(b, error == null && loaded),
        };
      }
    }
    // A held view keeps its own bounds, so it takes none from before the pause.
    const [b, error, segmentSnapshot] = normalIn(coordinates.bounds, hold && !held);
    return {
      bounds: b,
      error,
      segmentSnapshot,
      kept: keep(b, error == null && loaded),
    };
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

  /** Has each line tell the page what it lost at now. */
  checkLost(now: TimeStamp): void {
    // The lines of a group draw one signal, so the first that takes samples answers for
    // all of them. Each line still checks, as only a check ends its read of the stamps.
    Map.groupBy(this.lines, (l) => l.state.group ?? l.key).forEach((lines) => {
      const answers = lines.map((l) => l.findLost(now));
      const lost = answers.find((answer) => answer != null) ?? line.NOT_LOST;
      lines.forEach((l) => l.reportLost(lost));
    });
  }

  // dataBounds returns the y bounds of each visible line over its span inside x. A line
  // with no time there gives none.
  private dataBounds(coordinates: Coordinates, x: bounds.Bounds): line.DataBounds[] {
    return this.visibleLines.flatMap((el) => {
      const window = bounds.intersection([coordinates.span(el.key), x]);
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
