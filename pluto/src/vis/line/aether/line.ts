// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Instrumentation } from "@synnaxlabs/alamos";
import { lineplot, UnexpectedError } from "@synnaxlabs/client";
import {
  type Aggregation,
  bounds,
  box,
  color,
  DataType,
  deep,
  type destructor,
  map,
  MultiSeries,
  POINTS_PER_GROUP,
  scale,
  type Series,
  type SeriesDigest,
  TimeSpan,
  TimeStamp,
  type unit,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import { convert } from "@/vis/line/aether/convert";
import {
  bridgeVertices,
  buildDrawOperations,
  DEFAULT_OVERLAP_THRESHOLD,
  type DrawOperation,
  finiteRuns,
  strokesAt,
  valueAt,
} from "@/vis/line/aether/draw";
import FRAG_SHADER from "@/vis/line/aether/frag.glsl?raw";
import { pair } from "@/vis/line/aether/pair";
import { reduce } from "@/vis/line/aether/reduce";
import F32_VERT_SHADER from "@/vis/line/aether/vert_f32.glsl?raw";
import HYBRID_VERT_SHADER from "@/vis/line/aether/vert_hybrid.glsl?raw";
import { lossZ, useWatch, type Watch } from "@/vis/line/aether/watch";
import { render } from "@/vis/render";

const lostZ = z.object({
  x: lossZ.nullable().default(null),
  y: lossZ.nullable().default(null),
});

/** How the channel of each axis of a line lost its data. Null for one that did not. */
export type Lost = z.infer<typeof lostZ>;

/** The answer for a line that lost no data. */
export const NOT_LOST: Lost = { x: null, y: null };

export const stateZ = z.object({
  x: telem.seriesSourceSpecZ,
  y: telem.seriesSourceSpecZ,
  /**
   * Tells how often the channel of each axis sends, so the line knows when the channel
   * stopped. The line never reports an axis with none as lost.
   */
  spacing: z
    .object({
      x: telem.numberSourceSpecZ.optional(),
      y: telem.numberSourceSpecZ.optional(),
    })
    .default({}),
  /**
   * The unit that each axis draws in. Samples in another unit convert to it, and the
   * line breaks where they cannot. Empty draws the samples as they were recorded.
   */
  units: z
    .object({ x: z.string().default(""), y: z.string().default("") })
    .default({ x: "", y: "" }),
  /** What the line lost, which the worker sets. */
  lost: lostZ.default(NOT_LOST),
  label: z.string().optional(),
  /**
   * Lines with one tooltip group list under one heading in a tooltip, such as the lines
   * of one channel across ranges.
   */
  tooltipGroup: z.string().optional(),
  /** The name of the line in its tooltip group, such as its range. */
  tooltipLabel: z.string().optional(),
  /**
   * Lines with one group draw one signal across the windows of their sources, such as
   * the lines of one channel across ranges. On a time axis they split the time between
   * them, so each time draws from one line.
   */
  group: z.string().optional(),
  color: color.colorZ,
  strokeWidth: lineplot.lineZ.shape.strokeWidth,
  visible: z.boolean().default(true),
  /** The number of aggregation groups the line draws per pixel column. */
  groupsPerColumn: z
    .number()
    .positive()
    .default(1 / 2),
  /** True when the line reports no loading while it has no data. */
  loadingHidden: z.boolean().default(false),
  /**
   * The x value that the line draws at zero, such as the start of a range on an axis
   * that shows time from each range's zero. Undefined draws x as is.
   */
  zero: TimeStamp.z.optional(),
  /** True when the line draws over the other lines of its axis. */
  raised: z.boolean().default(false),
  /** Fades the line toward the background. The legend and tooltip do not fade. */
  opacity: z.number().min(0).max(1).default(1),
});

// A zoom waits this long for its span to hold before the line's sources read for it.
const ZOOM_SETTLE = TimeSpan.milliseconds(150);

// The line reduces data by this when its y source reports no aggregation.
const DEFAULT_AGGREGATION: Aggregation = "min_max";

type Result = telem.Result<[bounds.Bounds, MultiSeries]>;

const isLoading = ({ status }: Result): boolean => status.variant === "loading";

// Returns the x series that pair with the series of y by alignment.
const pairedX = (hold: pair.Hold, x: Result, y: Result): MultiSeries => {
  if (x.stamps !== true)
    return hold.x(x.data[1], x.time, y.data[1], y.time, x.lookBack);
  hold.release();
  return pair.stamps(x.data[1], y.data[1], y.time);
};

type LoadingState = "none" | "loading" | "fetching";

const loadingState = (
  x: Result,
  y: Result,
  loaded: boolean,
  hidden: boolean,
): LoadingState => {
  if (!isLoading(x) && !isLoading(y)) return "none";
  if (loaded || (x.data[1].length > 0 && y.data[1].length > 0)) return "fetching";
  return hidden ? "none" : "loading";
};

export type State = z.input<typeof stateZ>;
export type ParsedState = z.infer<typeof stateZ>;

export interface FindResult {
  key: string;
  position: xy.XY;
  value: xy.XY;
  color: color.Color;
  label?: string;
  tooltipGroup?: string;
  tooltipLabel?: string;
  /** The unit of the y value. Empty when nobody knows it. */
  units: string;
  /** The label of the y axis of the line. */
  axisLabel?: string;
  bounds: bounds.Bounds;
}

/** A point that a line drew. */
export interface DrawnFindResult extends FindResult {
  /**
   * True when the line has a stroke at the target, or the point is within
   * HOVER_DISTANCE pixels of it. False when a gap in the line is at the target.
   */
  near: boolean;
}

/** Bounds of a line's data, and whether a source still loads the data. */
export interface DataBounds {
  bounds: bounds.Bounds;
  loading: boolean;
  /** Set when the bounds end at the newest sample. */
  edge?: telem.Edge;
}

export interface LineProps {
  /**
   * A box in pixel space representing the region of the display that the line should be
   * rendered in. The root of the pixel coordinate system is the top left of the canvas.
   */
  region: box.Box;
  /** An XY scale that maps from the data space to decimal space. */
  dataToDecimalScale: scale.XY;
  /**
   * The span of x, in axis values, that the line reads and draws. The line finds no
   * point outside it. Defaults to every value.
   */
  span?: bounds.Bounds;
}

/** The pass of the lines that are not raised. */
export const LINES: render.Pass = { key: "lines", canvas: "gl" };
/** The pass of the raised lines, which draw over every other line. */
export const RAISED_LINES: render.Pass = { key: "raisedLines", canvas: "gl" };
const PLAIN_PASSES = [LINES];
const RAISED_PASSES = [RAISED_LINES];

export interface LayoutContext extends render.LayoutContext, LineProps {}

/** What a line draws in a frame. The line keeps it once the frame draws. */
export interface Layout {
  /** The props of the line, with a scale that maps x values instead of axis values. */
  props: LineProps;
  /** The reduced samples that the line draws. */
  ops: DrawOperation[];
  /** The bounds of the x data of ops. */
  xBounds: bounds.Bounds;
  /** The group size that reduced ops. */
  groupSize: number;
  /** The aggregation of the data of ops. */
  aggregation: Aggregation;
  /** How the sources of ops load. */
  loadingState: LoadingState;
  /** True once both sources leave loading, until either source or spec changes. */
  loaded: boolean;
  /**
   * True when a series of y holds x by its clock, even while a time is unknown, so the
   * next reads ask x for its look-back.
   */
  held: boolean;
  /** The log2 span of the view that the line read. */
  zoom?: number;
}

// The corners of the quad that draws one segment, as a triangle strip. x is 0 at the
// start sample and 1 at the end sample, and y is the side of the line.
const CORNERS = new Float32Array([0, -1, 0, 1, 1, -1, 1, 1]);
const CORNER_COUNT = CORNERS.length / 2;

// The attribute locations that the vertex shaders fix with layout qualifiers: the x and
// the y of the start and the end sample of a segment.
const CORNER_ATTR = 0;
const X_ATTRS = [1, 2];
const Y_ATTRS = [3, 4];
// The attributes of the interleaved x and y values of a bridge, in order.
const BRIDGE_ATTRS = [X_ATTRS[0], Y_ATTRS[0], X_ATTRS[1], Y_ATTRS[1]];
const BRIDGE_STRIDE = BRIDGE_ATTRS.length * Float32Array.BYTES_PER_ELEMENT;

export class GLProgram extends render.GLProgram {
  private readonly vao: WebGLVertexArrayObject;
  private bridgeBuffer?: WebGLBuffer;

  constructor(ctx: render.GLContext, vertShader: string, fragShader: string) {
    super(ctx, vertShader, fragShader);
    const { gl, buffers } = ctx;
    const vao = gl.createVertexArray();
    if (vao == null)
      throw new UnexpectedError("webgl: failed to create vertex array object");
    const corners = buffers.gl.createBuffer();
    if (corners == null)
      throw new UnexpectedError("Failed to create buffer from WebGL context");
    this.vao = vao;
    gl.bindVertexArray(vao);
    gl.bindBuffer(gl.ARRAY_BUFFER, corners);
    buffers.gl.bufferData(gl.ARRAY_BUFFER, CORNERS, gl.STATIC_DRAW);
    gl.vertexAttribPointer(CORNER_ATTR, 2, gl.FLOAT, false, 0, 0);
    gl.enableVertexAttribArray(CORNER_ATTR);
    for (const loc of [...X_ATTRS, ...Y_ATTRS]) {
      gl.enableVertexAttribArray(loc);
      gl.vertexAttribDivisor(loc, 1);
    }
    gl.bindVertexArray(null);
  }

  /** Sets the program as active, with its vertex array bound. */
  override setAsActive(): destructor.Destructor {
    const { gl } = this.renderCtx;
    const clear = super.setAsActive();
    gl.bindVertexArray(this.vao);
    return () => {
      gl.bindVertexArray(null);
      clear();
    };
  }

  bindState(
    { strokeWidth, color: c, opacity }: ParsedState,
    background: color.Color,
  ): void {
    const { region, dpr } = this.renderCtx;
    // The program draws with no blending, so a faded line is an opaque color.
    const alpha = opacity * color.opacity(c);
    this.uniformColor("u_color", alpha === 1 ? c : color.over(c, background, alpha));
    this.uniformFloat("u_half_width", lineWidth(strokeWidth, dpr) / 2);
    // GL truncates the viewport to whole device pixels.
    this.uniformXY("u_viewport", {
      x: Math.trunc(box.width(region) * dpr),
      y: Math.trunc(box.height(region) * dpr),
    });
  }

  /** Sets the scale from the samples of the next draws to clip space. */
  bindScale(
    dataScaleTransform: scale.XYTransformT,
    regionTransform: scale.XYTransformT,
  ): void {
    const aggregateScale = xy.scale(dataScaleTransform.scale, regionTransform.scale);
    const aggregateOffset = xy.translate(
      xy.scale(regionTransform.scale, dataScaleTransform.offset),
      regionTransform.offset,
    );
    this.uniformXY("u_scale_aggregate", aggregateScale);
    this.uniformXY("u_offset_aggregate", aggregateOffset);
  }

  /** Draws every segment of each finite run of op. */
  draw(op: DrawOperation): void {
    const { x, y, xOffset, yOffset } = op;
    for (const [first, count] of finiteRuns(op)) {
      this.bindSamples(x, X_ATTRS, xOffset + first);
      this.bindSamples(y, Y_ATTRS, yOffset + first);
      this.drawSegments(count - 1);
    }
  }

  /** Draws the segments that {@link bridgeVertices} returns. */
  bridges(vertices: Float32Array): void {
    const { gl, buffers } = this.renderCtx;
    this.bridgeBuffer ??= buffers.gl.createBuffer() ?? undefined;
    if (this.bridgeBuffer == null)
      throw new UnexpectedError("Failed to create buffer from WebGL context");
    gl.bindBuffer(gl.ARRAY_BUFFER, this.bridgeBuffer);
    buffers.gl.bufferData(gl.ARRAY_BUFFER, vertices, gl.DYNAMIC_DRAW);
    const size = Float32Array.BYTES_PER_ELEMENT;
    BRIDGE_ATTRS.forEach((loc, i) =>
      gl.vertexAttribPointer(loc, 1, gl.FLOAT, false, BRIDGE_STRIDE, i * size),
    );
    this.drawSegments(vertices.length / BRIDGE_ATTRS.length);
  }

  // Points each attribute of locs at a sample of series, from sample on. Only the y
  // attributes of the uint8 program are integers, so a uint8 x converts to float.
  private bindSamples(series: Series, locs: number[], sample: number): void {
    const { gl } = this.renderCtx;
    const glDataType = render.glDataType(series);
    const density = glDataType.density.valueOf();
    const uint8 = glDataType.equals(DataType.UINT8);
    const type = uint8 ? gl.UNSIGNED_BYTE : gl.FLOAT;
    gl.bindBuffer(gl.ARRAY_BUFFER, this.renderCtx.buffers.get(series));
    locs.forEach((loc, i) => {
      const offset = (sample + i) * density;
      if (uint8 && locs === Y_ATTRS)
        gl.vertexAttribIPointer(loc, 1, type, density, offset);
      else gl.vertexAttribPointer(loc, 1, type, false, density, offset);
    });
  }

  private drawSegments(count: number): void {
    const { gl, stats } = this.renderCtx;
    gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, CORNER_COUNT, count);
    stats.addDraw(CORNER_COUNT * count);
  }
}

/** @returns the width in device pixels of a line of strokeWidth. */
const lineWidth = (strokeWidth: number, dpr: number): number =>
  Math.max((3 * strokeWidth * dpr + 5) / 8, 1);

interface Programs {
  // Draws uint8 data with float32 timestamps. It is the fast path for common channels
  // such as actuator states.
  uint8Hybrid: GLProgram;
  // Draws float32 data, and the data of every other channel type.
  float32: GLProgram;
}

const compile = (ctx: render.GLContext): Programs => ({
  uint8Hybrid: new GLProgram(ctx, HYBRID_VERT_SHADER, FRAG_SHADER),
  float32: new GLProgram(ctx, F32_VERT_SHADER, FRAG_SHADER),
});

export class Context {
  private static readonly CONTEXT_KEY = aether.createContextKey<Context>(
    "pluto-line-gl-program",
  );
  readonly renderCtx: render.GLContext;
  /** Not set when the context was lost at the mount, until its restore. */
  private programs?: Programs;

  private constructor(renderCtx: render.GLContext) {
    this.renderCtx = renderCtx;
    this.programs = render.createPrograms(renderCtx.gl, () => compile(renderCtx));
    renderCtx.onRestore(() => {
      this.programs = compile(renderCtx);
    });
  }

  getProgram(dataType: DataType): GLProgram {
    const { programs } = this;
    if (programs == null)
      throw new UnexpectedError("no line programs: the WebGL context is lost");
    return dataType.equals(DataType.UINT8) ? programs.uint8Hybrid : programs.float32;
  }

  static create(ctx: aether.Context, renderCtx: render.GLContext): Context {
    const line = new Context(renderCtx);
    ctx.set(Context.CONTEXT_KEY, line);
    return line;
  }

  static use(ctx: aether.Context): Context {
    const glProgram = ctx.get(Context.CONTEXT_KEY);
    if (glProgram == null) throw new UnexpectedError("GLProgram not found");
    return glProgram;
  }
}

interface InternalState {
  instrumentation: Instrumentation;
  lineCtx: Context;
  xTelem: telem.SeriesSource;
  stopListeningXTelem?: destructor.Destructor;
  yTelem: telem.SeriesSource;
  stopListeningYTelem?: destructor.Destructor;
  xWatch?: Watch;
  yWatch?: Watch;
  requestRender: render.Requestor;
  reducer: reduce.Reducer;
  // xBounds, layout, yBounds, and findByXValue share the hold. A source serves one
  // snapshot at a time, so the calls of a frame get the series that the first one held.
  hold: pair.Hold;
  xConverter: convert.Converter;
  yConverter: convert.Converter;
  // xConversion turns the recorded x values into the unit of the x axis. xBounds, the
  // first read of a frame, sets it.
  xConversion?: unit.Conversion;
  // drawn is the layout of the last frame that drew the line.
  drawn: Omit<Layout, "props">;
  // settleTimer runs until the zoom of drawn has held for ZOOM_SETTLE.
  settleTimer?: ReturnType<typeof setTimeout>;
  background: color.Color;
}

export class Line
  extends aether.Leaf<typeof stateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "line";
  override schema: typeof stateZ = stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    const createOptions: telem.CreateOptions = {
      onStatusChange: status.useAdder(ctx),
    };
    const { xTelem, yTelem } = i;
    i.xTelem = telem.useSource(ctx, this.state.x, i.xTelem, createOptions);
    i.yTelem = telem.useSource(ctx, this.state.y, i.yTelem, createOptions);
    const { x, y } = this.state;
    const prev = this.prevState;
    i.drawn ??= {
      ops: [],
      xBounds: bounds.INVALID,
      groupSize: 1,
      aggregation: DEFAULT_AGGREGATION,
      loadingState: "none",
      loaded: false,
      held: false,
    };
    if (
      i.xTelem !== xTelem ||
      i.yTelem !== yTelem ||
      !deep.equal(x, prev.x) ||
      !deep.equal(y, prev.y)
    )
      i.drawn = { ...i.drawn, loaded: false };
    i.instrumentation = alamos.useInstrumentation(ctx, "line");
    i.lineCtx = Context.use(ctx);
    i.requestRender = render.useRequestor(ctx);
    i.background = theming.use(ctx).colors.gray.l0;
    i.reducer ??= new reduce.Reducer(i.lineCtx.renderCtx.glData);
    i.hold ??= new pair.Hold();
    const { units } = this.state;
    if (i.xConverter?.units !== units.x) {
      i.xConverter = new convert.Converter(units.x);
      i.xConversion = undefined;
    }
    if (i.yConverter?.units !== units.y) i.yConverter = new convert.Converter(units.y);
    i.stopListeningXTelem?.();
    i.stopListeningYTelem?.();
    i.stopListeningXTelem = i.xTelem.onChange(() => i.requestRender("data"));
    i.stopListeningYTelem = i.yTelem.onChange(() => i.requestRender("data"));
    const { xWatch, yWatch } = i;
    i.xWatch = useWatch(ctx, this.state.spacing.x, xWatch);
    i.yWatch = useWatch(ctx, this.state.spacing.y, yWatch);
    if (i.xWatch !== xWatch || i.yWatch !== yWatch)
      this.reportLost({ x: i.xWatch?.loss ?? null, y: i.yWatch?.loss ?? null });
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    clearTimeout(i.settleTimer);
    i.xTelem.cleanup?.();
    i.yTelem.cleanup?.();
    i.xWatch?.close();
    i.yWatch?.close();
    i.reducer.release();
    i.hold.release();
    i.requestRender("layout");
  }

  /** True while the first load of a source runs and the line drew no data for it. */
  get loading(): boolean {
    return this.internal.drawn.loadingState === "loading";
  }

  /** True while a source loads after its first load, or while the line drew data. */
  get fetching(): boolean {
    return this.internal.drawn.loadingState === "fetching";
  }

  /**
   * @returns what the line lost at now, or null when no new sample can arrive on it: it
   * is hidden, or its window is over. It reads what the line drew last, and draws
   * nothing.
   */
  findLost(now: TimeStamp): Lost | null {
    const { xWatch, yWatch } = this.internal;
    const y = this.state.visible ? this.readY() : null;
    if (y?.streaming !== true) {
      xWatch?.close();
      yWatch?.close();
      return null;
    }
    return {
      x: xWatch?.check(this.readX(), now) ?? null,
      y: yWatch?.check(y, now) ?? null,
    };
  }

  /** Tells the page what the line lost. */
  reportLost(lost: Lost): void {
    const { x, y } = this.state.lost;
    if (lost.x !== x || lost.y !== y) this.setState((p) => ({ ...p, lost }));
  }

  /** The pass that the line draws in: raised lines draw over the others. */
  get passes(): readonly render.Pass[] {
    return this.state.raised ? RAISED_PASSES : PLAIN_PASSES;
  }

  // shift is the amount that the axis value of a sample is less than its x value.
  private get shift(): number {
    const { zero } = this.state;
    return zero == null ? 0 : Number(zero.valueOf());
  }

  // toAxis returns the axis value of a recorded x value.
  private toAxis(x: number): number {
    return convert.value(x, this.internal.xConversion) - this.shift;
  }

  // toRecorded returns the bounds of x values that show in the bounds b of the axis.
  private toRecorded(b: bounds.Bounds): bounds.Bounds {
    const { shift } = this;
    const back = this.internal.xConversion?.invert();
    return {
      lower: convert.value(b.lower + shift, back),
      upper: convert.value(b.upper + shift, back),
    };
  }

  // absolute returns props whose scale maps the x value of a sample instead of its axis
  // value, so the line reads and draws its sources as if its axis had no shift and no
  // unit of its own.
  private absolute(props: LineProps): LineProps {
    const { shift } = this;
    const { xConversion } = this.internal;
    if (shift === 0 && xConversion == null) return props;
    const s = props.dataToDecimalScale;
    return {
      ...props,
      dataToDecimalScale:
        xConversion == null
          ? s.translate(s.x.dim(-shift), 0)
          : new scale.XY(convert.scale(s.x, xConversion), s.y),
      span: this.toRecorded(props.span ?? bounds.INFINITE),
    };
  }

  // drawsX and drawsY return true when the samples of a series can show on the axis.
  // All x samples of a frame convert alike, because one scale reads and draws them.
  private drawsX(s: Series): boolean {
    const { xConverter, xConversion } = this.internal;
    const { mismatched, conversion } = xConverter.of(s);
    return !mismatched && conversion === xConversion;
  }

  private drawsY(s: Series): boolean {
    return !this.internal.yConverter.of(s).mismatched;
  }

  // shownX returns x with only the samples that can show on the axis.
  private shownX(x: Result): Result {
    const { data, time, lookBack } = x;
    const shows = (s: Series) => this.drawsX(s);
    if (data[1].series.every(shows) && lookBack?.data.series.every(shows) !== false)
      return x;
    const pick = (from: MultiSeries, by: MultiSeries): MultiSeries =>
      new MultiSeries(from.series.filter((_, i) => shows(by.series[i])));
    const shown = pick(data[1], data[1]);
    return {
      ...x,
      data: [shown.bounds, shown],
      time: time && pick(time, data[1]),
      lookBack: lookBack && {
        ...lookBack,
        data: pick(lookBack.data, lookBack.data),
        time: pick(lookBack.time, lookBack.data),
      },
    };
  }

  // yGroups returns the series of y that can show, one group for each conversion. A
  // source with bounds and no samples keeps its bounds.
  private yGroups(y: MultiSeries): [MultiSeries, unit.Conversion | undefined][] {
    if (y.series.length === 0) return [[y, undefined]];
    const { yConverter } = this.internal;
    const first = yConverter.of(y.series[0]);
    if (!first.mismatched && y.series.every((s) => yConverter.of(s) === first))
      return [[y, first.conversion]];
    const groups = new Map<unit.Conversion | undefined, Series[]>();
    for (const s of y.series) {
      const { mismatched, conversion } = yConverter.of(s);
      if (!mismatched) map.getOrInsert(groups, conversion, () => []).push(s);
    }
    return Array.from(groups, ([conversion, series]) => [
      series.length === y.series.length ? y : new MultiSeries(series),
      conversion,
    ]);
  }

  // readX and readY read a source, and keep the units that its samples convert from.
  private readX(props?: telem.ValueProps): Result {
    const { xTelem, xConverter } = this.internal;
    const x = xTelem.value(props);
    xConverter.labels = x.labels;
    return x;
  }

  private readY(props?: telem.ValueProps): Result {
    const { yTelem, yConverter } = this.internal;
    const y = yTelem.value(props);
    yConverter.labels = y.labels;
    return y;
  }

  // Asks x for its look-back while the last frame that drew held x.
  private xProps(props: telem.ValueProps): telem.ValueProps {
    return this.internal.drawn.held ? { ...props, lookBack: pair.LOOK_BACK } : props;
  }

  /**
   * @returns the bounds of x's samples, widened to the look-back values that y's
   * samples hold.
   */
  xBounds(): DataBounds {
    const { hold, drawn, xConverter } = this.internal;
    const recorded = this.readX(this.xProps({}));
    const newest = recorded.data[1].series.findLast(
      (s) => !xConverter.of(s).mismatched,
    );
    this.internal.xConversion = newest && xConverter.of(newest).conversion;
    const x = this.shownX(recorded);
    let [b] = x.data;
    if (drawn.held) {
      // widen reads the hold's last call, so the hold takes this frame's data first.
      pairedX(hold, x, this.readY());
      b = hold.widen(b);
    }
    return {
      bounds: { lower: this.toAxis(b.lower), upper: this.toAxis(b.upper) },
      loading: isLoading(x),
      edge: x.edge,
    };
  }

  /**
   * @param axisWindow - the visible x range. Bounds cover only samples whose x value
   * falls inside it; when the window is non-finite or clips out every sample, the
   * source's full bounds are used instead.
   * @returns the y bounds of this line's samples inside the window.
   */
  yBounds(axisWindow: bounds.Bounds): DataBounds {
    const { hold } = this.internal;
    const xWindow = this.toRecorded(axisWindow);
    const valueProps = { extremesKept: true, bounds: xWindow };
    const y = this.readY(valueProps);
    const [b, yData] = y.data;
    const groups = this.yGroups(yData);
    const all = bounds.union(
      groups.map(([g, conversion]) =>
        convert.bounds(g === yData ? b : g.bounds, conversion),
      ),
    );
    if (!bounds.isFinite(xWindow)) return { bounds: all, loading: isLoading(y) };
    const x = this.shownX(this.readX(this.xProps(valueProps)));
    const xs = pairedX(hold, x, y);
    const shown = bounds.union(
      groups.map(([g, conversion]) =>
        convert.bounds(
          pair.windowBounds(xs, g, xWindow, DEFAULT_OVERLAP_THRESHOLD, bounds.INVALID),
          conversion,
        ),
      ),
    );
    return {
      bounds: bounds.isFinite(shown) ? shown : all,
      loading: isLoading(x) || isLoading(y),
    };
  }

  findByXValue(props: LineProps, axisTarget: number): FindResult {
    const { hold, yConverter } = this.internal;
    const target = this.toRecorded(bounds.construct(axisTarget, axisTarget)).lower;
    const absolute = this.absolute(props);
    const span = absolute.span ?? bounds.INFINITE;
    const valueProps = this.read(view(absolute), span);
    const xResult = this.shownX(this.readX(this.xProps(valueProps)));
    const yResult = this.readY(valueProps);
    const [xBounds] = xResult.data;
    const [, yData] = yResult.data;
    const found = pick(
      pairedX(hold, xResult, yResult).series,
      yData.series.filter((s) => this.drawsY(s)),
      target,
    );
    const { key } = this;
    const { color, label, tooltipGroup, tooltipLabel, units } = this.state;
    const result = {
      key,
      color,
      label,
      tooltipGroup,
      tooltipLabel,
      units: units.y,
      position: { x: 0, y: 0 },
      value: { x: NaN, y: NaN },
      bounds: { lower: 0, upper: 0 },
    };
    if (found == null || !this.state.visible || !bounds.contains(span, target))
      return result;
    const { x, ySeries, alignment } = found;
    if (!bounds.contains(span, x) || !reaches(absolute, xBounds, target, x))
      return result;
    const { conversion } = yConverter.of(ySeries);
    result.value = {
      x: this.toAxis(x),
      y: convert.value(Number(ySeries.atAlignment(alignment, true)), conversion),
    };
    result.bounds = { ...convert.bounds(ySeries.bounds, conversion) };

    result.position = {
      x: props.dataToDecimalScale.x.pos(result.value.x),
      y: props.dataToDecimalScale.y.pos(result.value.y),
    };
    return result;
  }

  /**
   * @param layout - The layout of the line in this frame, when it laid out in this
   * frame. Without it, the line finds the points of the last frame that drew it.
   * @returns the point the line drew whose x is nearest target, and the y bounds of
   * every point drawn. The value of a point the line reduced has float32 precision.
   */
  findDrawnByXValue(
    props: LineProps,
    axisTarget: number,
    layout?: Layout,
  ): DrawnFindResult {
    const { key } = this;
    const { color, label, tooltipGroup, tooltipLabel, units, visible } = this.state;
    const result: DrawnFindResult = {
      key,
      color,
      label,
      tooltipGroup,
      tooltipLabel,
      units: units.y,
      position: { x: 0, y: 0 },
      value: { x: NaN, y: NaN },
      bounds: { lower: 0, upper: 0 },
      near: false,
    };
    const { ops: drawn, xBounds } = layout ?? this.internal.drawn;
    const target = this.toRecorded(bounds.construct(axisTarget, axisTarget)).lower;
    const absolute = this.absolute(props);
    const span = absolute.span ?? bounds.INFINITE;
    const found =
      visible && bounds.contains(span, target) ? nearest(drawn, target, span) : null;
    if (found == null) return result;
    const [op, i] = found;
    const foundX = Number(op.x.at(op.xOffset + i, true));
    if (!reaches(absolute, xBounds, target, foundX)) return result;
    result.value = { x: this.toAxis(foundX), y: valueAt(op, i) };
    result.bounds = bounds.union(
      drawn.map(({ y, yOffset, count, conversion }) =>
        convert.bounds(y.boundsFor(yOffset, yOffset + count), conversion),
      ),
    );
    result.position = props.dataToDecimalScale.pos(result.value);
    result.near = within(absolute, target, foundX) || strokesAt(drawn, target);
    return result;
  }

  // read returns the value props of a view. A zoom gives the sources points only once
  // its span holds, so a fast zoom does not read the spans it passes through. A pan
  // reads at once.
  private read(
    { bounds: b, width }: reduce.View,
    span: bounds.Bounds,
  ): telem.ValueProps {
    const { drawn, settleTimer } = this.internal;
    if (zoomOf(b) !== drawn.zoom || settleTimer != null) return { bounds: b, span };
    const perGroup = POINTS_PER_GROUP[drawn.aggregation];
    return { bounds: b, points: width * this.state.groupsPerColumn * perGroup, span };
  }

  /**
   * Reads the sources over the view of ctx and reduces their samples to what the line
   * draws. The reads can start a fetch.
   */
  layout(ctx: LayoutContext): Layout {
    const { drawn, reducer, hold, yConverter } = this.internal;
    const props = this.absolute(ctx);
    const span = props.span ?? bounds.INFINITE;
    if (!this.state.visible) return { ...drawn, props, ops: [], loadingState: "none" };
    const { groupsPerColumn, loadingHidden } = this.state;
    const v = view(props);
    const zoom = zoomOf(v.bounds);
    const valueProps = this.read(v, span);
    const x = this.shownX(this.readX(this.xProps(valueProps)));
    const y = this.readY(valueProps);
    // A line whose span holds no time draws nothing, as when another line of its group
    // draws all of its window. Its sources still read the span, so they fetch no tiles.
    if (!(span.lower < span.upper))
      return { ...drawn, props, zoom, ops: [], loadingState: "none" };
    // Full-resolution data reduces with the aggregation of the source's reduced reads.
    const aggregation = y.aggregation ?? DEFAULT_AGGREGATION;
    // A gap in a source that has not loaded can hold samples not yet read.
    const complete = x.status.variant === "success" && y.status.variant === "success";
    const paired = pairedX(hold, x, y);
    let full = buildDrawOperations(
      paired,
      y.data[1],
      DEFAULT_OVERLAP_THRESHOLD,
      complete ? y.stretches : undefined,
    );
    if (!y.data[1].series.every((s) => this.drawsY(s)))
      full = full.filter((op) => this.drawsY(op.y));
    for (const op of full) op.conversion = yConverter.of(op.y).conversion;
    const groupSize = reduce.groupSize(
      full,
      v,
      groupsPerColumn,
      aggregation,
      drawn.groupSize,
    );
    const cut =
      x.stamps === true && bounds.isFinite(v.bounds)
        ? reduce.inView(full, v.bounds, groupSize)
        : full;
    return {
      props,
      ops: reducer.reduce(cut, aggregation, groupSize),
      xBounds: x.data[0],
      groupSize,
      aggregation,
      loadingState: loadingState(x, y, drawn.loaded, loadingHidden),
      loaded: drawn.loaded || (!isLoading(x) && !isLoading(y)),
      held: hold.holding,
      zoom,
    };
  }

  /** Keeps what layout drew, and waits for a new zoom to hold. */
  afterDraw(layout: Layout): void {
    const { internal: i } = this;
    if (layout.zoom !== i.drawn.zoom) {
      clearTimeout(i.settleTimer);
      i.settleTimer = setTimeout(() => {
        i.settleTimer = undefined;
        i.requestRender("data");
      }, ZOOM_SETTLE.milliseconds);
    }
    // The frame that starts to hold x read x with no look-back.
    if (layout.held && !i.drawn.held) i.requestRender("data");
    i.drawn = layout;
  }

  /** Draws the reduced samples of layout on the GL canvas. */
  draw({ props, ops }: Layout): void {
    if (ops.length === 0) return;
    const { lineCtx: ctx } = this.internal;
    const { dataToDecimalScale } = props;
    const span = props.span ?? bounds.INFINITE;
    const buffered = ops.filter((op) => op.tail !== true);
    buffered.forEach(({ x, y }) => {
      ctx.renderCtx.buffers.update(x);
      ctx.renderCtx.buffers.update(y);
    });
    this.internal.instrumentation.L.debug("render", () => ({
      key: this.key,
      scale: dataToDecimalScale.transform,
      props: props.region,
      ops: digests(ops),
    }));
    // A tile that crosses an edge of the span reads whole, so the clip stops the line
    // at the edge.
    const clearClip = bounded(span)
      ? ctx.renderCtx.scissor(clip(props, span), xy.ZERO, ["gl"])
      : undefined;
    try {
      const regionTransform = ctx.renderCtx.scaleRegion(props.region).transform;
      // Each op but a tail draws with the program of its y GL data type, one pass per
      // type. A tail draws with the bridges.
      for (let i = 0; i < buffered.length; i++) {
        const dt = render.glDataType(buffered[i].y);
        let drawn = false;
        for (let j = 0; j < i && !drawn; j++)
          drawn = render.glDataType(buffered[j].y).equals(dt);
        if (!drawn)
          this.drawPass(ctx, buffered, dt, dataToDecimalScale, regionTransform);
      }
      const bridges = bridgeVertices(ops, dataToDecimalScale);
      if (bridges.length > 0) {
        const bridgeProg = ctx.getProgram(DataType.FLOAT32);
        const clearBridgeProg = bridgeProg.setAsActive();
        bridgeProg.bindState(this.state, this.internal.background);
        bridgeProg.bindScale(scale.XY.IDENTITY.transform, regionTransform);
        bridgeProg.bridges(bridges);
        clearBridgeProg();
      }
    } finally {
      clearClip?.();
    }
  }

  // Draws the ops whose y data has the GL data type dt.
  private drawPass(
    ctx: Context,
    ops: DrawOperation[],
    dt: DataType,
    dataToDecimalScale: scale.XY,
    regionTransform: scale.XYTransformT,
  ): void {
    const prog = ctx.getProgram(dt);
    const clearProg = prog.setAsActive();
    prog.bindState(this.state, this.internal.background);
    for (let i = 0; i < ops.length; i++) {
      const op = ops[i];
      if (!render.glDataType(op.y).equals(dt)) continue;
      prog.bindScale(offsetScale(dataToDecimalScale, op).transform, regionTransform);
      prog.draw(op);
    }
    clearProg();
  }
}

// view returns the part of the x range that the region shows.
const view = ({ region, dataToDecimalScale }: LineProps): reduce.View => {
  const decimalToData = dataToDecimalScale.x.reverse();
  return {
    bounds: { lower: decimalToData.pos(0), upper: decimalToData.pos(1) },
    width: box.width(region),
  };
};

// zoomOf returns the log2 span of view bounds b.
const zoomOf = (b: bounds.Bounds): number => Math.ceil(Math.log2(bounds.span(b)));

// bounded is true when span has a finite edge.
const bounded = ({ lower, upper }: bounds.Bounds): boolean =>
  Number.isFinite(lower) || Number.isFinite(upper);

// clip returns the part of the region that span covers, in pixels.
const clip = (
  { region, dataToDecimalScale: { x } }: LineProps,
  span: bounds.Bounds,
): box.Box => {
  const toPixel = (v: number): number =>
    box.left(region) + x.pos(v) * box.width(region);
  const left = bounds.clamp(box.xBounds(region), toPixel(span.lower));
  const right = bounds.clamp(box.xBounds(region), toPixel(span.upper));
  return box.construct(
    { x: left, y: box.top(region) },
    { x: Math.max(left, right), y: box.bottom(region) },
  );
};

// Returns the op and op index of the sample in span whose x is nearest target. The x
// samples of each op must ascend.
const nearest = (
  ops: DrawOperation[],
  target: number,
  span: bounds.Bounds,
): [DrawOperation, number] | null => {
  let found: [DrawOperation, number] | null = null;
  let distance = Infinity;
  for (const op of ops) {
    const { x, xOffset, count } = op;
    const gaps = x.nonFiniteRanges;
    const first = Math.max(0, pair.search(x, span.lower, gaps) - xOffset);
    const end = Math.min(count, pair.search(x, span.upper, gaps) - xOffset);
    const after = bounds.clamp(
      { lower: first, upper: end },
      pair.search(x, target, gaps) - xOffset,
    );
    for (const i of [pair.finiteBefore(x, xOffset + after, gaps) - xOffset, after]) {
      if (i < first || i >= end) continue;
      const d = Math.abs(Number(x.at(xOffset + i, true)) - target);
      if (Number.isNaN(d) || d >= distance) continue;
      found = [op, i];
      distance = d;
    }
  }
  return found;
};

interface Picked {
  /** The x value of the sample. */
  x: number;
  /** The y series that holds the sample's alignment. */
  ySeries: Series;
  alignment: bigint;
}

// Returns the x sample whose y value a line shows at target: of the samples that a
// series of ys pairs with, the first finite one at or above target, or the last finite
// one when target is past every one. Series of xs on two clocks can cover one span in
// any order, so the x value picks the sample, not the order of xs. Returns null when
// none pairs.
const pick = (xs: Series[], ys: Series[], target: number): Picked | null => {
  let above: Picked | null = null;
  let below: Picked | null = null;
  const at = (x: Series, y: Series, i: number): Picked => ({
    x: Number(x.at(i, true)),
    ySeries: y,
    alignment: x.alignment + BigInt(i) * x.alignmentMultiple,
  });
  pair.forEach(xs, ys, DEFAULT_OVERLAP_THRESHOLD, (x, y, start, end) => {
    const m = x.alignmentMultiple;
    const lo = Number((start - x.alignment + m - 1n) / m);
    const hi = Number((end - x.alignment + m - 1n) / m);
    const gaps = x.nonFiniteRanges;
    const i = Math.max(pair.search(x, target, gaps), pair.finiteFrom(x, lo, gaps));
    if (i < hi) {
      const p = at(x, y, i);
      if (above == null || p.x < above.x) above = p;
      return;
    }
    const j = pair.finiteBefore(x, hi, gaps);
    if (j < lo) return;
    const p = at(x, y, j);
    if (below == null || p.x > below.x) below = p;
  });
  return above ?? below;
};

/**
 * How far in pixels the pointer may sit from a value of a line and still point at it.
 * Outside a line's window it keeps a short range easy to point at when zoomed out.
 */
export const HOVER_DISTANCE = 12;

// reaches is true if a line has a value at target: target is inside xBounds, the bounds
// of the line's x data (its window when x is time), or x, the x of the point found, is
// within HOVER_DISTANCE pixels of it.
const reaches = (
  props: LineProps,
  xBounds: bounds.Bounds,
  target: number,
  x: number,
): boolean => {
  if (target >= xBounds.lower && target <= xBounds.upper) return true;
  return within(props, target, x);
};

// within is true if x is within HOVER_DISTANCE pixels of target.
const within = (
  { dataToDecimalScale: { x: scale }, region }: LineProps,
  target: number,
  x: number,
): boolean =>
  Math.abs(scale.pos(x) - scale.pos(target)) * box.width(region) <= HOVER_DISTANCE;

// offsetScale returns the scale of the GL samples of op.
const offsetScale = (axis: scale.XY, op: DrawOperation): scale.XY => {
  const { x, y: axisY } = axis;
  const y = convert.scale(axisY, op.conversion);
  const recorded = y === axisY ? axis : new scale.XY(x, y);
  return recorded.translate(
    x.dim(Number(render.glOffset(op.x))),
    y.dim(Number(render.glOffset(op.y))),
  );
};

export const REGISTRY: aether.ComponentRegistry = { [Line.TYPE]: Line };

interface DrawOperationDigest extends Omit<DrawOperation, "x" | "y"> {
  x: SeriesDigest;
  y: SeriesDigest;
}

const digests = (ops: DrawOperation[]): DrawOperationDigest[] =>
  ops.map((op) => ({ ...op, x: op.x.digest, y: op.y.digest }));
