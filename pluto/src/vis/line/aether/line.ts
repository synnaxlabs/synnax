// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Instrumentation } from "@synnaxlabs/alamos";
import { UnexpectedError } from "@synnaxlabs/client";
import {
  type Aggregation,
  bounds,
  box,
  color,
  DataType,
  deep,
  type destructor,
  type direction,
  type MultiSeries,
  POINTS_PER_GROUP,
  scale,
  type Series,
  type SeriesDigest,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import { z } from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import {
  bridgeVertices,
  buildDrawOperations,
  DEFAULT_OVERLAP_THRESHOLD,
  type DrawOperation,
  finiteRuns,
} from "@/vis/line/aether/draw";
import FRAG_SHADER from "@/vis/line/aether/frag.glsl?raw";
import { pair } from "@/vis/line/aether/pair";
import { reduce } from "@/vis/line/aether/reduce";
import F32_VERT_SHADER from "@/vis/line/aether/vert_f32.glsl?raw";
import HYBRID_VERT_SHADER from "@/vis/line/aether/vert_hybrid.glsl?raw";
import { render } from "@/vis/render";

export const stateZ = z.object({
  x: telem.seriesSourceSpecZ,
  y: telem.seriesSourceSpecZ,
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
  strokeWidth: z.number().default(1),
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

const safelyGetDataValue = (
  series: number,
  index: number,
  data: MultiSeries,
): number => {
  if (series === -1 || index === -1 || series >= data.series.length) return NaN;
  return Number(data.series[series].at(index));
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
  units?: string;
  bounds: bounds.Bounds;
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

interface TranslationBufferCacheEntry {
  glBuffer: WebGLBuffer;
  jsBuffer: Float32Array;
}

const dataTypeToGLProgram = (
  gl: WebGL2RenderingContext,
  dataType: DataType,
): number => {
  if (dataType.equals(DataType.UINT8)) return gl.UNSIGNED_BYTE;
  return gl.FLOAT;
};

export class GLProgram extends render.GLProgram {
  private readonly translationBufferCache = new Map<
    string,
    TranslationBufferCacheEntry
  >();
  private segmentBuffer?: WebGLBuffer;

  constructor(ctx: render.Context, vertShader: string, fragShader: string) {
    super(ctx, vertShader, fragShader);
    this.translationBufferCache = new Map();
  }

  bindState(
    { strokeWidth, color: c, opacity }: ParsedState,
    background: color.Color,
  ): number {
    // The program draws with no blending, so a faded line is an opaque color.
    this.uniformColor(
      "u_color",
      opacity === 1 ? c : color.over(c, background, opacity),
    );
    return this.attrStrokeWidth(strokeWidth);
  }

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

  draw(op: DrawOperation, instances: number): void {
    const { gl, stats } = this.renderCtx;
    const { x, y, xOffset, yOffset } = op;
    this.bindAttrBuffer("x", x.glBuffer, 1, xOffset, x.glDataType);
    this.bindAttrBuffer("y", y.glBuffer, 1, yOffset, y.glDataType);
    for (const [first, count] of finiteRuns(op)) {
      gl.drawArraysInstanced(gl.LINE_STRIP, first, count, instances);
      stats.addDraw(count * instances);
    }
  }

  /** Draws one segment per pair of vertices, given as interleaved float32 x and y. */
  segments(vertices: Float32Array, instances: number): void {
    const { gl, stats, buffers } = this.renderCtx;
    this.segmentBuffer ??= buffers.gl.createBuffer() ?? undefined;
    if (this.segmentBuffer == null)
      throw new UnexpectedError("Failed to create buffer from WebGL context");
    gl.bindBuffer(gl.ARRAY_BUFFER, this.segmentBuffer);
    buffers.gl.bufferData(gl.ARRAY_BUFFER, vertices, gl.DYNAMIC_DRAW);
    this.bindAttrBuffer("x", this.segmentBuffer, 2, 0, DataType.FLOAT32);
    this.bindAttrBuffer("y", this.segmentBuffer, 2, 1, DataType.FLOAT32);
    const count = vertices.length / 2;
    gl.drawArraysInstanced(gl.LINES, 0, count, instances);
    stats.addDraw(count * instances);
  }

  /**
   * Binds buffer to the attribute of dir, reading one value every stride values from
   * the value at alignment.
   */
  private bindAttrBuffer(
    dir: direction.Crude,
    buffer: WebGLBuffer,
    stride: number,
    alignment: number,
    dataType: DataType,
  ): void {
    const { gl } = this.renderCtx;
    gl.bindBuffer(gl.ARRAY_BUFFER, buffer);
    const aLoc = gl.getAttribLocation(this.prog, `a_${dir}`);
    const glDataType = dataTypeToGLProgram(gl, dataType);
    const density = dataType.density.valueOf();

    if (dataType.equals(DataType.UINT8))
      gl.vertexAttribIPointer(
        aLoc,
        1,
        glDataType, // e.g., gl.UNSIGNED_BYTE
        density * stride,
        density * alignment,
      );
    else
      gl.vertexAttribPointer(
        aLoc,
        1,
        glDataType,
        false,
        density * stride,
        density * alignment,
      );

    gl.enableVertexAttribArray(aLoc);
  }
  private getAndBindTranslationBuffer(
    strokeWidth: number,
  ): TranslationBufferCacheEntry {
    const { gl, buffers } = this.renderCtx;
    const key = `${this.renderCtx.aspect}:${strokeWidth}`;
    const existing = this.translationBufferCache.get(key);
    if (existing != null) {
      gl.bindBuffer(gl.ARRAY_BUFFER, existing.glBuffer);
      return existing;
    }
    const buf = buffers.gl.createBuffer();
    if (buf == null)
      throw new UnexpectedError("Failed to create buffer from WebGL context");
    const translationBuffer = newTranslationBuffer(this.renderCtx.aspect, strokeWidth);
    gl.bindBuffer(gl.ARRAY_BUFFER, buf);
    buffers.gl.bufferData(gl.ARRAY_BUFFER, translationBuffer, gl.DYNAMIC_DRAW);
    const entry = { glBuffer: buf, jsBuffer: translationBuffer };
    this.translationBufferCache.set(key, entry);
    return entry;
  }

  /**
   * Applies stroke width by drawing the line several times, each with a slight offset:
   * once centered, then once left, right, above, and below. More passes make the line
   * thicker and cost more to draw.
   */
  private attrStrokeWidth(strokeWidth: number): number {
    const { gl } = this.renderCtx;
    const { jsBuffer } = this.getAndBindTranslationBuffer(strokeWidth);
    const loc = gl.getAttribLocation(this.prog, "a_translate");
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribDivisor(loc, 1);
    return jsBuffer.length / 2;
  }
}

interface Programs {
  // Draws uint8 data with float32 timestamps. It is the fast path for common channels
  // such as actuator states.
  uint8Hybrid: GLProgram;
  // Draws float32 data, and the data of every other channel type.
  float32: GLProgram;
}

const compile = (ctx: render.Context): Programs => ({
  uint8Hybrid: new GLProgram(ctx, HYBRID_VERT_SHADER, FRAG_SHADER),
  float32: new GLProgram(ctx, F32_VERT_SHADER, FRAG_SHADER),
});

export class Context {
  private static readonly CONTEXT_KEY = "pluto-line-gl-program";
  readonly renderCtx: render.Context;
  private programs: Programs;

  private constructor(renderCtx: render.Context) {
    this.renderCtx = renderCtx;
    this.programs = compile(renderCtx);
    renderCtx.onRestore(() => {
      this.programs = compile(renderCtx);
    });
  }

  getProgram(dataType: DataType): GLProgram {
    if (dataType.equals(DataType.UINT8)) return this.programs.uint8Hybrid;
    return this.programs.float32;
  }

  static create(ctx: aether.Context, renderCtx: render.Context): Context {
    const line = new Context(renderCtx);
    ctx.set(Context.CONTEXT_KEY, line);
    return line;
  }

  static use(ctx: aether.Context): Context {
    const glProgram = ctx.get<Context>(Context.CONTEXT_KEY);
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
  requestRender: render.Requestor;
  reducer: reduce.Reducer;
  // xBounds, render, yBounds, and findByXValue share the hold. A source serves one
  // snapshot at a time, so the calls of a frame get the series that the first one held.
  hold: pair.Hold;
  // zoom is the log2 span of the last bounds drawn, and settleTimer runs until that
  // zoom has held for ZOOM_SETTLE.
  zoom?: number;
  settleTimer?: ReturnType<typeof setTimeout>;
  // aggregation and loadingState come from the data the line last drew.
  aggregation?: Aggregation;
  loadingState?: LoadingState;
  // loaded is true once both sources leave loading, until either source or spec
  // changes.
  loaded?: boolean;
  // drawn holds the ops of the last render, xBounds the bounds of its x data, and
  // groupSize the size that reduced them.
  drawn: DrawOperation[];
  xBounds: bounds.Bounds;
  groupSize: number;
  background: color.Color;
}

export class Line extends aether.Leaf<typeof stateZ, InternalState> {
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
    if (
      i.xTelem !== xTelem ||
      i.yTelem !== yTelem ||
      !deep.equal(x, prev.x) ||
      !deep.equal(y, prev.y)
    )
      i.loaded = false;
    i.instrumentation = alamos.useInstrumentation(ctx, "line");
    i.lineCtx = Context.use(ctx);
    i.requestRender = render.useRequestor(ctx);
    i.background = theming.use(ctx).colors.gray.l0;
    i.reducer ??= new reduce.Reducer();
    i.hold ??= new pair.Hold();
    i.drawn ??= [];
    i.xBounds ??= bounds.INVALID;
    i.groupSize ??= 1;
    i.stopListeningXTelem?.();
    i.stopListeningYTelem?.();
    i.stopListeningXTelem = i.xTelem.onChange(() => i.requestRender("data"));
    i.stopListeningYTelem = i.yTelem.onChange(() => i.requestRender("data"));
    i.requestRender("layout");
  }

  override afterDelete(): void {
    const { internal: i } = this;
    clearTimeout(i.settleTimer);
    i.xTelem.cleanup?.();
    i.yTelem.cleanup?.();
    i.reducer.release();
    i.hold.release();
    i.requestRender("layout");
  }

  /** True while the first load of a source runs and the line drew no data for it. */
  get loading(): boolean {
    return this.internal.loadingState === "loading";
  }

  /** True while a source loads after its first load, or while the line drew data. */
  get fetching(): boolean {
    return this.internal.loadingState === "fetching";
  }

  /** True when the line draws over the other lines of its axis. */
  get raised(): boolean {
    return this.state.raised;
  }

  // shift is the amount that the axis value of a sample is less than its x value.
  private get shift(): number {
    const { zero } = this.state;
    return zero == null ? 0 : Number(zero.valueOf());
  }

  // absolute returns props whose scale maps the x value of a sample instead of its axis
  // value, so the line reads and draws its sources as if its axis had no shift.
  private absolute(props: LineProps): LineProps {
    const { shift } = this;
    if (shift === 0) return props;
    const s = props.dataToDecimalScale;
    const span = props.span ?? bounds.INFINITE;
    return {
      ...props,
      dataToDecimalScale: s.translate(s.x.dim(-shift), 0),
      span: { lower: span.lower + shift, upper: span.upper + shift },
    };
  }

  // Asks x for its look-back while the line holds x.
  private xProps(props: telem.ValueProps): telem.ValueProps {
    return this.internal.hold.holding ? { ...props, lookBack: pair.LOOK_BACK } : props;
  }

  /**
   * @returns the bounds of x's samples, widened to the look-back values that y's
   * samples hold.
   */
  xBounds(): DataBounds {
    const { xTelem, yTelem, hold } = this.internal;
    const x = xTelem.value(this.xProps({}));
    let b = x.data[0];
    if (hold.holding) {
      // widen reads the hold's last call, so the hold takes this frame's data first.
      pairedX(hold, x, yTelem.value());
      b = hold.widen(b);
    }
    const { shift } = this;
    return {
      bounds: { lower: b.lower - shift, upper: b.upper - shift },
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
    const { xTelem, yTelem, hold } = this.internal;
    const { shift } = this;
    const xWindow = {
      lower: axisWindow.lower + shift,
      upper: axisWindow.upper + shift,
    };
    const valueProps = { extremesKept: true, bounds: xWindow };
    const y = yTelem.value(valueProps);
    const [b, yData] = y.data;
    if (!bounds.isFinite(xWindow)) return { bounds: b, loading: isLoading(y) };
    const x = xTelem.value(this.xProps(valueProps));
    return {
      bounds: pair.windowBounds(
        pairedX(hold, x, y),
        yData,
        xWindow,
        DEFAULT_OVERLAP_THRESHOLD,
        b,
      ),
      loading: isLoading(x) || isLoading(y),
    };
  }

  findByXValue(props: LineProps, axisTarget: number): FindResult {
    const { xTelem, yTelem, hold } = this.internal;
    const { shift } = this;
    const target = axisTarget + shift;
    const absolute = this.absolute(props);
    const span = absolute.span ?? bounds.INFINITE;
    const valueProps = this.read(view(absolute), span);
    const xResult = xTelem.value(this.xProps(valueProps));
    const yResult = yTelem.value(valueProps);
    const [xBounds] = xResult.data;
    const [, yData] = yResult.data;
    const xData = pairedX(hold, xResult, yResult);
    let [index, series] = [-1, -1];
    xData.series.find((x, i) => {
      const v = pair.search(x, target);
      const valid = v < x.length;
      if (valid) [index, series] = [v, i];
      return valid;
    });
    // A target past every sample takes the last finite one, and reaches decides.
    for (let i = xData.series.length - 1; index === -1 && i >= 0; i--) {
      const last = pair.finiteBefore(xData.series[i], xData.series[i].length);
      if (last !== -1) [index, series] = [last, i];
    }
    const { key } = this;
    const { color, label, tooltipGroup, tooltipLabel } = this.state;
    const result = {
      key,
      color,
      label,
      tooltipGroup,
      tooltipLabel,
      position: { x: 0, y: 0 },
      value: { x: NaN, y: NaN },
      bounds: { lower: 0, upper: 0 },
    };

    if (
      index === -1 ||
      series === -1 ||
      !this.state.visible ||
      !bounds.contains(span, target)
    )
      return result;

    const xSeries = xData.series[series];
    const alignment = xSeries.alignment + BigInt(index) * xSeries.alignmentMultiple;
    let ySeries: Series | undefined;
    pair.forEach(
      [xSeries],
      yData.series,
      DEFAULT_OVERLAP_THRESHOLD,
      (_, y, start, end) => {
        if (alignment >= start && alignment < end) ySeries ??= y;
      },
    );
    if (ySeries == null) return result;
    const x = safelyGetDataValue(series, index, xData);
    if (!bounds.contains(span, x) || !reaches(absolute, xBounds, target, x))
      return result;
    result.value.x = x - shift;

    result.value.y = Number(ySeries.atAlignment(alignment, true));

    result.bounds = { ...ySeries.bounds };

    result.position = {
      x: props.dataToDecimalScale.x.pos(result.value.x),
      y: props.dataToDecimalScale.y.pos(result.value.y),
    };
    return result;
  }

  /**
   * @returns the point the line drew at its last render whose x is nearest target, and
   * the y bounds of every point drawn. The value of a point the line reduced has
   * float32 precision.
   */
  findDrawnByXValue(props: LineProps, axisTarget: number): FindResult {
    const { key, shift } = this;
    const { color, label, tooltipGroup, tooltipLabel, visible } = this.state;
    const result: FindResult = {
      key,
      color,
      label,
      tooltipGroup,
      tooltipLabel,
      position: { x: 0, y: 0 },
      value: { x: NaN, y: NaN },
      bounds: { lower: 0, upper: 0 },
    };
    const { drawn } = this.internal;
    const target = axisTarget + shift;
    const absolute = this.absolute(props);
    const span = absolute.span ?? bounds.INFINITE;
    const found =
      visible && bounds.contains(span, target) ? nearest(drawn, target, span) : null;
    if (found == null) return result;
    const [{ x, y, xOffset, yOffset }, i] = found;
    const foundX = Number(x.at(xOffset + i, true));
    if (!reaches(absolute, this.internal.xBounds, target, foundX)) return result;
    result.value = { x: foundX - shift, y: Number(y.at(yOffset + i, true)) };
    result.bounds = bounds.union(
      drawn.map((op) => op.y.boundsFor(op.yOffset, op.yOffset + op.count)),
    );
    result.position = props.dataToDecimalScale.pos(result.value);
    return result;
  }

  // read returns the value props of the view. A zoom gives the sources points only once
  // its span holds, so a fast zoom does not read the spans it passes through. A pan
  // reads at once.
  private read(
    { bounds: b, width }: reduce.View,
    span: bounds.Bounds,
  ): telem.ValueProps {
    const { internal: i } = this;
    const zoom = Math.ceil(Math.log2(bounds.span(b)));
    if (zoom !== i.zoom) {
      i.zoom = zoom;
      clearTimeout(i.settleTimer);
      i.settleTimer = setTimeout(() => {
        i.settleTimer = undefined;
        i.requestRender("data");
      }, ZOOM_SETTLE.milliseconds);
    }
    if (i.settleTimer != null) return { bounds: b, span };
    const perGroup = POINTS_PER_GROUP[i.aggregation ?? DEFAULT_AGGREGATION];
    return { bounds: b, points: width * this.state.groupsPerColumn * perGroup, span };
  }

  render(axisProps: LineProps): void {
    const { internal: i } = this;
    if (this.deleted) return;
    const props = this.absolute(axisProps);
    const span = props.span ?? bounds.INFINITE;
    if (!this.state.visible) {
      i.loadingState = undefined;
      i.drawn = [];
      return;
    }
    const { xTelem, yTelem, lineCtx: ctx, reducer, hold } = i;
    const { groupsPerColumn, loadingHidden } = this.state;
    const { dataToDecimalScale } = props;
    const v = view(props);
    const valueProps = this.read(v, span);
    const x = xTelem.value(this.xProps(valueProps));
    const y = yTelem.value(valueProps);
    // A line whose span holds no time draws nothing, as when another line of its group
    // draws all of its window. Its sources still read the span, so they fetch no tiles.
    if (!(span.lower < span.upper)) {
      i.loadingState = undefined;
      i.drawn = [];
      return;
    }
    i.xBounds = x.data[0];
    i.loadingState = loadingState(x, y, i.loaded === true, loadingHidden);
    if (!isLoading(x) && !isLoading(y)) i.loaded = true;
    // Full-resolution data reduces with the aggregation of the source's reduced reads.
    i.aggregation = y.aggregation ?? DEFAULT_AGGREGATION;
    // A gap in a source that has not loaded can hold samples not yet read.
    const complete = x.status.variant === "success" && y.status.variant === "success";
    const full = buildDrawOperations(
      pairedX(hold, x, y),
      y.data[1],
      DEFAULT_OVERLAP_THRESHOLD,
      complete ? y.stretches : undefined,
    );
    const size = reduce.groupSize(full, v, groupsPerColumn, i.aggregation, i.groupSize);
    i.groupSize = size;
    const cut =
      x.stamps === true && bounds.isFinite(v.bounds)
        ? reduce.inView(full, v.bounds, size)
        : full;
    const ops = reducer.reduce(cut, i.aggregation, size);
    i.drawn = ops;
    if (ops.length === 0) return;
    ops.forEach(({ x, y }) => {
      x.updateGLBuffer(ctx.renderCtx.buffers);
      y.updateGLBuffer(ctx.renderCtx.buffers);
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
      // Each op draws with the program of its y GL data type, one pass per type.
      const first = ops[0].y.glDataType;
      this.drawPass(ctx, ops, first, dataToDecimalScale, regionTransform);
      for (let i = 1; i < ops.length; i++) {
        const dt = ops[i].y.glDataType;
        if (dt.equals(first)) continue;
        let drawn = false;
        for (let j = 1; j < i && !drawn; j++) drawn = ops[j].y.glDataType.equals(dt);
        if (!drawn) this.drawPass(ctx, ops, dt, dataToDecimalScale, regionTransform);
      }
      const bridges = bridgeVertices(ops, dataToDecimalScale);
      if (bridges.length > 0) {
        const bridgeProg = ctx.getProgram(DataType.FLOAT32);
        const clearBridgeProg = bridgeProg.setAsActive();
        const bridgeInstances = bridgeProg.bindState(
          this.state,
          this.internal.background,
        );
        bridgeProg.bindScale(scale.XY.IDENTITY.transform, regionTransform);
        bridgeProg.segments(bridges, bridgeInstances);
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
    const instances = prog.bindState(this.state, this.internal.background);
    for (let i = 0; i < ops.length; i++) {
      const op = ops[i];
      if (!op.y.glDataType.equals(dt)) continue;
      prog.bindScale(offsetScale(dataToDecimalScale, op).transform, regionTransform);
      prog.draw(op, instances);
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

// HOVER_DISTANCE is how far in pixels a found point may sit from a target outside the
// line's window, so a short range stays easy to point at when zoomed out.
const HOVER_DISTANCE = 12;

// reaches is true if a line has a value at target: target is inside xBounds, the bounds
// of the line's x data (its window when x is time), or x, the x of the point found, is
// within HOVER_DISTANCE pixels of it.
const reaches = (
  { dataToDecimalScale: { x: scale }, region }: LineProps,
  xBounds: bounds.Bounds,
  target: number,
  x: number,
): boolean => {
  if (target >= xBounds.lower && target <= xBounds.upper) return true;
  const pixels = Math.abs(scale.pos(x) - scale.pos(target)) * box.width(region);
  return pixels <= HOVER_DISTANCE;
};

/** Keeps the offset copies of a thick line close together. */
const THICKNESS_DIVISOR = 5000;

const newTranslationBuffer = (aspect: number, strokeWidth: number): Float32Array =>
  replicateBuffer(newDirectionBuffer(aspect), Math.ceil(strokeWidth)).map(
    (v, i) => Math.floor(i / DIRECTION_COUNT) * (1 / (THICKNESS_DIVISOR * aspect)) * v,
  );

const DIRECTION_COUNT = 5;

const newDirectionBuffer = (aspect: number): Float32Array =>
  // prettier-ignore
  new Float32Array([
    0, 0, // center
    0, aspect,  // top
    0, -aspect,  // bottom
    1, 0, // right
    -1, 0, // left
  ]);

const replicateBuffer = (buf: Float32Array, times: number): Float32Array => {
  const newBuf = new Float32Array(buf.length * times);
  for (let i = 0; i < times; i++) newBuf.set(buf, i * buf.length);
  return newBuf;
};

const offsetScale = (scale: scale.XY, op: DrawOperation): scale.XY =>
  scale.translate(
    scale.x.dim(Number(op.x.glOffset)),
    scale.y.dim(Number(op.y.glOffset)),
  );

export const REGISTRY: aether.ComponentRegistry = { [Line.TYPE]: Line };

interface DrawOperationDigest extends Omit<DrawOperation, "x" | "y"> {
  x: SeriesDigest;
  y: SeriesDigest;
}

const digests = (ops: DrawOperation[]): DrawOperationDigest[] =>
  ops.map((op) => ({ ...op, x: op.x.digest, y: op.y.digest }));
