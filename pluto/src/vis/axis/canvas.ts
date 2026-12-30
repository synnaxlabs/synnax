// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  bounds,
  box,
  color,
  dimensions,
  type location,
  map,
  xy,
  zod,
} from "@synnaxlabs/x";

import {
  type Axis,
  type AxisProps,
  type AxisState,
  axisStateZ,
  BREAK_HEIGHT,
  BREAK_WIDTH,
  type Layout,
  type MeasuredTick,
  type ParsedAxisState,
} from "@/vis/axis/axis";
import {
  newTickFactory,
  type Tick,
  type TickFactory,
  type TickSegment,
} from "@/vis/axis/ticks";
import type { draw2d } from "@/vis/draw2d";
import type { render } from "@/vis/render";

const TICK_LINE_SIZE = 5;
const TICK_PADDING = 6;
// The space in pixels that a label keeps from a seam or an anchor.
const LABEL_GAP = 8;
// The offset in pixels of each stroke of a break's mark from its seam, and the width of
// a stroke.
const BREAK_STROKES = [-3, 3];
const BREAK_STROKE_WIDTH = 5;
const OPEN_BREAK_ALPHA = 0.35;

// The space in pixels between the tick labels of an axis and its outer edge.
const EDGE_PADDING = 6;
// Least space between a y axis's end tick labels and its ends.
const END_PADDING = 3;

/**
 * @returns the baseline of a y axis tick label, centered on its tick unless that would
 * put the label past an end of the axis, in which case it moves inward.
 */
const labelBaseline = (position: number, height: number, size: number): number =>
  bounds.clamp(
    { lower: height + END_PADDING, upper: size - END_PADDING },
    position + height / 2,
  );
const FILL_TEXT_OPTIONS: draw2d.FillTextOptions = { useAtlas: true };

const AXES: Record<
  location.Outer,
  (ctx: render.Context, state: ParsedAxisState) => Axis
> = {
  bottom: (ctx, state) => new Bottom(ctx, state),
  top: (ctx, state) => new Top(ctx, state),
  left: (ctx, state) => new LeftCanvas(ctx, state),
  right: (ctx, state) => new Right(ctx, state),
};

export const newCanvas = (
  loc: location.Outer,
  ctx: render.Context,
  state: ParsedAxisState,
): Axis => AXES[loc](ctx, state);

export class Base {
  renderCtx: render.Context;
  state: ParsedAxisState;
  tickFactory: TickFactory;

  constructor(ctx: render.Context, state: ParsedAxisState) {
    this.renderCtx = ctx;
    this.state = state;
    this.tickFactory = newTickFactory(this.state);
  }

  setState(state: AxisState): void {
    this.state = zod.parse(axisStateZ, state, { label: "axis" });
    this.tickFactory = newTickFactory(state);
  }

  // measurer returns a function that measures a label in the font of the axis, once for
  // each label.
  protected measurer(): Measure {
    const sizes = new Map<string, dimensions.Dimensions>();
    const { text } = this.renderCtx;
    return (label) =>
      map.getOrInsert(sizes, label, () =>
        text.dimensions(label, this.state.font, FILL_TEXT_OPTIONS),
      );
  }

  // measureTicks returns each tick with the size of its label, and the largest size.
  protected measureTicks(
    ticks: Tick[],
    measure: Measure,
  ): { ticks: MeasuredTick[]; max: dimensions.Dimensions } {
    let max = dimensions.ZERO;
    const measured = ticks.map((tick) => {
      const d = measure(tick.label);
      max = dimensions.max([max, d]);
      return { ...tick, dimensions: d };
    });
    return { ticks: measured, max };
  }

  // beginDraw starts the path of the axis in its color and font.
  protected beginDraw(): void {
    const { lower2d: canvas } = this.renderCtx;
    canvas.beginPath();
    const hexColor = color.hex(this.state.color);
    canvas.strokeStyle = hexColor;
    canvas.fillStyle = hexColor;
    canvas.font = this.state.font;
    canvas.textAlign = "left";
    canvas.textBaseline = "alphabetic";
  }

  protected drawLine(start: xy.XY, end: xy.XY): void {
    const { lower2d: canvas } = this.renderCtx;
    canvas.moveTo(...xy.couple(start));
    canvas.lineTo(...xy.couple(end));
  }

  // drawBreakAxis draws the axis line from start along x with a gap at each seam, and a
  // mark of two strokes in each gap.
  protected drawBreakAxis(start: xy.XY, size: number, seams: number[]): void {
    let from = 0;
    [...seams, size + BREAK_WIDTH / 2].forEach((seam) => {
      const to = seam - BREAK_WIDTH / 2;
      if (to > from)
        this.drawLine(xy.translateX(start, from), xy.translateX(start, to));
      from = seam + BREAK_WIDTH / 2;
    });
    seams.forEach((seam) => this.drawBreakMark(start, seam));
  }

  private drawBreakMark(start: xy.XY, position: number): void {
    BREAK_STROKES.forEach((offset) => {
      const x = start.x + position + offset;
      this.drawLine(
        { x: x - BREAK_STROKE_WIDTH / 2, y: start.y + BREAK_HEIGHT / 2 },
        { x: x + BREAK_STROKE_WIDTH / 2, y: start.y - BREAK_HEIGHT / 2 },
      );
    });
  }

  // drawOpenBreaks strokes a faint mark at each decimal position of an open break.
  protected drawOpenBreaks(start: xy.XY, size: number, positions: number[] = []): void {
    const shown = positions.map((p) => p * size).filter((p) => p > 0 && p < size);
    if (shown.length === 0) return;
    const { lower2d: canvas } = this.renderCtx;
    canvas.beginPath();
    canvas.globalAlpha = OPEN_BREAK_ALPHA;
    shown.forEach((p) => this.drawBreakMark(start, p));
    canvas.stroke();
    canvas.globalAlpha = 1;
  }

  // xTicks returns the ticks of an x axis of size and the positions of the seams it
  // shows. With seams, each tick holds the label it draws, which is empty for a tick
  // that draws none.
  protected xTicks(
    props: AxisProps,
    size: number,
    measure: Measure,
  ): { ticks: Tick[]; seams: number[] } {
    const ticks = this.tickFactory.create({ ...props, size });
    const seams = seamPositions(props.segments, size);
    if (seams.length === 0) return { ticks, seams };
    const kept = ticks.filter((t) => !nearSeam(seams, t.position));
    const labels = labelsOf(kept, seams, labelEnds(props), measure);
    return { ticks: kept.map((t) => ({ ...t, label: labels.get(t) ?? "" })), seams };
  }

  // layoutX lays out an x axis. A label with no place inside the container is empty. It
  // still counts in the size, so the axis keeps its height as labels come and go.
  protected layoutX(props: AxisProps): Layout {
    const measure = this.measurer();
    const { ticks, seams } = this.xTicks(props, box.width(props.plot), measure);
    const { ticks: measured, max } = this.measureTicks(ticks, measure);
    const size = max.height + TICK_LINE_SIZE + TICK_PADDING + EDGE_PADDING;
    return { props, ticks: placeLabels(measured, labelEnds(props)), seams, size };
  }

  private static START_BOUND = bounds.construct(-1, 1);

  protected maybeDrawGrid(
    size: number,
    ticks: Tick[],
    f: (tick: Tick) => [xy.XY, xy.XY],
  ): void {
    const { showGrid, gridColor } = this.state;
    if (showGrid) {
      const startBound = Base.START_BOUND;
      const endBound = bounds.construct(size - 1, size + 1);
      const { lower2d: canvas } = this.renderCtx;
      canvas.beginPath();
      canvas.strokeStyle = color.hex(gridColor);
      ticks.forEach((tick) => {
        if (
          bounds.contains(startBound, tick.position) ||
          bounds.contains(endBound, tick.position)
        )
          return;
        this.drawLine(...f(tick));
      });
      canvas.stroke();
    }
  }
}

// labelStart returns the start of the label of an x axis tick, centered on the tick.
const labelStart = ({ position, dimensions: { width } }: MeasuredTick): number =>
  position - width / 2;

// placeLabels moves each label of an x axis that passes ends inward until it is inside
// them. A label that would then come too close to the next one, or that is wider than
// ends, is empty.
const placeLabels = (ticks: MeasuredTick[], ends: bounds.Bounds): MeasuredTick[] =>
  ticks.map((tick, i) => {
    const { width } = tick.dimensions;
    const centered = labelStart(tick);
    const last = ends.upper - width;
    if (centered >= ends.lower && centered <= last) return tick;
    if (last < ends.lower) return { ...tick, label: "" };
    const start = bounds.clamp({ lower: ends.lower, upper: last }, centered);
    const [before, after] = [ticks[i - 1], ticks[i + 1]];
    const clear =
      start < centered
        ? before == null ||
          labelStart(before) + before.dimensions.width + LABEL_GAP <= start
        : after == null || start + width + LABEL_GAP <= labelStart(after);
    return clear ? { ...tick, labelStart: start } : { ...tick, label: "" };
  });

type Measure = (label: string) => dimensions.Dimensions;

// labelEnds returns the positions along an x axis of the edges of its container, which
// no label passes.
const labelEnds = ({ container, position }: AxisProps): bounds.Bounds => ({
  lower: box.left(container) - position.x,
  upper: box.right(container) - position.x,
});

// labelsOf returns the label that each tick draws. The first tick of each segment whose
// anchor label is clear of the seams and of the anchors before it, and inside ends,
// draws its anchor label. Any other tick after the anchor of its segment draws its
// label when it is clear of the seams and anchors, and inside ends.
const labelsOf = (
  ticks: Tick[],
  seams: number[],
  ends: bounds.Bounds,
  measure: Measure,
): Map<Tick, string> => {
  const extent = (position: number, label: string): bounds.Bounds => {
    const half = measure(label).width / 2;
    return { lower: position - half, upper: position + half };
  };
  const taken = seams.map((s) => ({
    lower: s - BREAK_WIDTH / 2,
    upper: s + BREAK_WIDTH / 2,
  }));
  const clear = (e: bounds.Bounds): boolean =>
    e.lower >= ends.lower &&
    e.upper <= ends.upper &&
    taken.every(
      (o) => e.upper + LABEL_GAP <= o.lower || e.lower >= o.upper + LABEL_GAP,
    );
  const labels = new Map<Tick, string>();
  // The position of the anchor of each segment.
  const anchors = new Map<number, number>();
  ticks.forEach((tick) => {
    const { segment, anchorLabel, position } = tick;
    if (segment == null || anchorLabel == null || anchors.has(segment)) return;
    const e = extent(position, anchorLabel);
    if (!clear(e)) return;
    taken.push(e);
    anchors.set(segment, position);
    labels.set(tick, anchorLabel);
  });
  ticks.forEach((tick) => {
    const anchor = tick.segment == null ? undefined : anchors.get(tick.segment);
    if (labels.has(tick) || (anchor != null && tick.position < anchor)) return;
    if (clear(extent(tick.position, tick.label))) labels.set(tick, tick.label);
  });
  return labels;
};

// seamPositions returns the position in pixels of each seam between two segments that
// the axis shows.
const seamPositions = (segments: TickSegment[] | undefined, size: number): number[] =>
  (segments ?? [])
    .slice(1)
    .map(({ position }) => position.lower * size)
    .filter((p) => p > 0 && p < size);

// nearSeam is true when position is inside the mark of a seam.
const nearSeam = (seams: number[], position: number): boolean =>
  seams.some((s) => Math.abs(s - position) < BREAK_WIDTH / 2);

export class Bottom extends Base implements Axis {
  layout(props: AxisProps): Layout {
    return this.layoutX(props);
  }

  draw({ props, ticks, seams }: Layout): void {
    const { lower2d: canvas } = this.renderCtx;
    const { plot, position: pos } = props;
    const { width: size, height: gridSize } = box.dims(plot);
    this.beginDraw();
    this.drawBreakAxis(pos, size, seams);
    ticks.forEach((tick) => {
      const { position, label, dimensions: d } = tick;
      this.drawLine(
        xy.translateX(pos, position),
        xy.translate(pos, { x: position, y: TICK_LINE_SIZE }),
      );
      if (label === "") return;
      canvas.fillText(
        label,
        pos.x + (tick.labelStart ?? labelStart(tick)),
        pos.y + TICK_LINE_SIZE + d.height + TICK_PADDING,
        FILL_TEXT_OPTIONS,
      );
    });
    canvas.stroke();
    this.drawOpenBreaks(pos, size, props.openBreaks);
    this.maybeDrawGrid(size, ticks, (tick) => [
      xy.translate(pos, "x", tick.position),
      xy.translate(pos, { x: tick.position, y: -gridSize }),
    ]);
  }
}

export class Top extends Base implements Axis {
  layout(props: AxisProps): Layout {
    return this.layoutX(props);
  }

  draw({ props, ticks, seams }: Layout): void {
    const { lower2d: canvas } = this.renderCtx;
    const { width: size, height: gridSize } = box.dims(props.plot);
    const p = xy.translate(props.position, "y", props.size);
    this.beginDraw();
    this.drawBreakAxis(p, size, seams);
    ticks.forEach((tick) => {
      const { position, label } = tick;
      this.drawLine(
        xy.translateX(p, position),
        xy.translate(p, { x: position, y: -TICK_LINE_SIZE }),
      );
      if (label === "") return;
      canvas.fillText(
        label,
        p.x + (tick.labelStart ?? labelStart(tick)),
        p.y - TICK_LINE_SIZE - TICK_PADDING,
        FILL_TEXT_OPTIONS,
      );
    });
    canvas.stroke();
    this.drawOpenBreaks(p, size, props.openBreaks);
    this.maybeDrawGrid(size, ticks, (tick) => [
      xy.translate(p, "x", tick.position),
      xy.translate(p, { x: tick.position, y: gridSize }),
    ]);
  }
}

class LeftCanvas extends Base implements Axis {
  layout(props: AxisProps): Layout {
    const ticks = this.tickFactory.create({ ...props, size: box.height(props.plot) });
    const measured = this.measureTicks(ticks, this.measurer());
    const size = measured.max.width + TICK_LINE_SIZE * 2 + EDGE_PADDING;
    return { props, ticks: measured.ticks, seams: [], size };
  }

  draw({ props, ticks }: Layout): void {
    const { lower2d: canvas } = this.renderCtx;
    const { height: size, width: gridSize } = box.dims(props.plot);
    const p = xy.translate(props.position, "x", props.size);
    this.beginDraw();
    this.drawLine(p, xy.translate(p, "y", size));
    ticks.forEach(({ position, label, dimensions: d }) => {
      this.drawLine(
        xy.translateY(p, position),
        xy.translate(p, { x: -TICK_LINE_SIZE, y: position }),
      );
      canvas.fillText(
        label,
        p.x - d.width - TICK_LINE_SIZE * 2,
        p.y + labelBaseline(position, d.height, size),
        FILL_TEXT_OPTIONS,
      );
    });
    canvas.stroke();
    this.maybeDrawGrid(size, ticks, (tick) => [
      xy.translate(p, "y", tick.position),
      xy.translate(p, { x: gridSize, y: tick.position }),
    ]);
  }
}

export class Right extends Base implements Axis {
  layout(props: AxisProps): Layout {
    const ticks = this.tickFactory.create({ ...props, size: box.height(props.plot) });
    const measured = this.measureTicks(ticks, this.measurer());
    const size = measured.max.width + TICK_LINE_SIZE + TICK_PADDING + EDGE_PADDING;
    return { props, ticks: measured.ticks, seams: [], size };
  }

  draw({ props, ticks }: Layout): void {
    const { lower2d: canvas } = this.renderCtx;
    const { position: pos } = props;
    const { height: size, width: gridSize } = box.dims(props.plot);
    this.beginDraw();
    this.drawLine(pos, xy.translateY(pos, size));
    ticks.forEach(({ position, label, dimensions: d }) => {
      this.drawLine(
        xy.translateY(pos, position),
        xy.translate(pos, { x: TICK_LINE_SIZE, y: position }),
      );
      canvas.fillText(
        label,
        pos.x + TICK_LINE_SIZE + TICK_PADDING,
        pos.y + labelBaseline(position, d.height, size),
        FILL_TEXT_OPTIONS,
      );
    });
    canvas.stroke();
    this.maybeDrawGrid(size, ticks, (tick) => [
      xy.translateY(pos, tick.position),
      xy.translate(pos, { x: -gridSize, y: tick.position }),
    ]);
  }
}
