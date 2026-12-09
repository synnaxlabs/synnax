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
  type MultiSeries,
  POINTS_PER_GROUP,
  type scale,
  type Series,
  type SeriesDigest,
  TimeSpan,
  TimeStamp,
  xy,
} from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { alamos } from "@/alamos/aether";
import { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { theming } from "@/theming/aether";
import {
  buildDrawOperations,
  chain,
  DEFAULT_OVERLAP_THRESHOLD,
  type DrawOperation,
  EDGE_SEGMENT_VALUES,
  edgeSegments,
  finiteRuns,
  type Place,
  placeOf,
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

/** The pass of the lines that are not raised. */
export const LINES: render.Pass = { key: "lines", canvas: "gl" };
/** The pass of the raised lines, which draw over every other line. */
export const RAISED_LINES: render.Pass = { key: "raisedLines", canvas: "gl" };
const PLAIN_PASSES = [LINES];
const RAISED_PASSES = [RAISED_LINES];

export interface LayoutContext extends render.LayoutContext, LineProps {}

/** What a line draws in a frame. */
export interface Layout {
  /** The props of the line, with a scale that maps x values instead of axis values. */
  props: LineProps;
  /** The reduced samples that the line draws. */
  ops: DrawOperation[];
}

// The corners of the quad that draws one segment, as a triangle strip. x is 0 at the
// start sample and 1 at the end sample, and y is the side of the line.
const CORNERS = new Float32Array([0, -1, 0, 1, 1, -1, 1, 1]);
const CORNER_COUNT = CORNERS.length / 2;

// The attribute locations that the vertex shaders fix with layout qualifiers.
const ATTR = {
  corner: 0,
  x0: 1,
  x1: 2,
  y0: 3,
  y1: 4,
  xBefore: 5,
  yBefore: 6,
  xAfter: 7,
  yAfter: 8,
  joined: 9,
} as const;
// The x and the y attributes of the sample before a segment, its start, its end, and
// the sample after it, in the order of the samples.
const X_ATTRS = [ATTR.xBefore, ATTR.x0, ATTR.x1, ATTR.xAfter];
const Y_ATTRS = [ATTR.yBefore, ATTR.y0, ATTR.y1, ATTR.yAfter];
// The attributes of an edge segment, in the order of its values.
const EDGE_ATTRS = [
  ATTR.xBefore,
  ATTR.yBefore,
  ATTR.x0,
  ATTR.y0,
  ATTR.x1,
  ATTR.y1,
  ATTR.xAfter,
  ATTR.yAfter,
];
const EDGE_STRIDE = EDGE_SEGMENT_VALUES * Float32Array.BYTES_PER_ELEMENT;
// The fewest samples of a run that draws from its series: the middle segments need a
// segment of the run on each side of them. A shorter run draws only edge segments.
const MIN_SERIES_RUN = 4;
// The count of samples at each end of a run that the CPU places for the vertex shader:
// the 3 that an edge segment reads, and one more for when the third equals the fourth.
const RUN_END_SAMPLES = 4;

// samePlace is true when places a and b of the x and y values in order are equal.
const samePlace = (values: Float32Array, a: number, b: number): boolean =>
  values[2 * a] === values[2 * b] && values[2 * a + 1] === values[2 * b + 1];

export class GLProgram extends render.GLProgram {
  private readonly vao: WebGLVertexArrayObject;
  private segmentBuffer?: WebGLBuffer;
  private readonly runEnds = new Float32Array(4 * RUN_END_SAMPLES);

  constructor(ctx: render.Context, vertShader: string, fragShader: string) {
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
    gl.vertexAttribPointer(ATTR.corner, 2, gl.FLOAT, false, 0, 0);
    gl.enableVertexAttribArray(ATTR.corner);
    for (const loc of [...X_ATTRS, ...Y_ATTRS]) {
      gl.enableVertexAttribArray(loc);
      gl.vertexAttribDivisor(loc, 1);
    }
    // Only edge segments read joined from a buffer.
    gl.vertexAttribDivisor(ATTR.joined, 1);
    gl.bindVertexArray(null);
  }

  /** Sets the program as active, with its vertex array bound. */
  override setAsActive(): destructor.Destructor {
    const clear = super.setAsActive();
    this.renderCtx.gl.bindVertexArray(this.vao);
    return clear;
  }

  bindState(
    { strokeWidth, color: c, opacity }: ParsedState,
    background: color.Color,
  ): void {
    const { region, dpr } = this.renderCtx;
    // A line that turns back over itself, as min-max data does, draws those pixels
    // twice, so a line with alpha would draw darker there. A faded or translucent line
    // is an opaque color instead.
    const alpha = opacity * color.opacity(c);
    this.uniformColor("u_color", alpha === 1 ? c : color.over(c, background, alpha));
    this.uniformFloat("u_half_width", (strokeWidth * dpr) / 2);
    // GL truncates the viewport to whole device pixels. The fragment shader finds each
    // pixel from the viewport, so a fraction left here would move it off its quad.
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

  /**
   * Draws one quad per segment of each finite run of op that has a segment of the run
   * on each side. The first and last segment of a run are edge segments. The samples
   * at each end of a run take their places in clip space from place, as the edge
   * segments do.
   */
  draw(op: DrawOperation, place: Place): void {
    const { x, y, xOffset, yOffset } = op;
    this.renderCtx.gl.vertexAttrib2f(ATTR.joined, 1, 1);
    for (const [first, count] of finiteRuns(op)) {
      if (count < MIN_SERIES_RUN) continue;
      const ends = this.runEnds;
      for (let k = 0; k < 2 * RUN_END_SAMPLES; k++) {
        const j = k < RUN_END_SAMPLES ? k : count - 2 * RUN_END_SAMPLES + k;
        const p = placeOf(op, first + j, place);
        ends[2 * k] = p.x;
        ends[2 * k + 1] = p.y;
      }
      // A sample placed apart from an equal neighbor would draw a short segment to it.
      this.uniformInt("u_count", count);
      this.uniformInt("u_head", samePlace(ends, 2, 3) ? 4 : 3);
      this.uniformInt("u_tail", samePlace(ends, 4, 5) ? 4 : 3);
      this.uniformXYArray("u_ends", ends);
      this.bindSamples(x, X_ATTRS, xOffset + first);
      this.bindSamples(y, Y_ATTRS, yOffset + first);
      this.drawSegments(count - 3);
    }
  }

  /** Draws the edge segments that {@link edgeSegments} returns, in clip space. */
  segments(values: Float32Array): void {
    const { gl, buffers } = this.renderCtx;
    this.uniformInt("u_count", 0);
    this.segmentBuffer ??= buffers.gl.createBuffer() ?? undefined;
    if (this.segmentBuffer == null)
      throw new UnexpectedError("Failed to create buffer from WebGL context");
    gl.bindBuffer(gl.ARRAY_BUFFER, this.segmentBuffer);
    buffers.gl.bufferData(gl.ARRAY_BUFFER, values, gl.DYNAMIC_DRAW);
    const size = Float32Array.BYTES_PER_ELEMENT;
    EDGE_ATTRS.forEach((loc, i) =>
      gl.vertexAttribPointer(loc, 1, gl.FLOAT, false, EDGE_STRIDE, i * size),
    );
    const joinedOffset = EDGE_ATTRS.length * size;
    gl.vertexAttribPointer(ATTR.joined, 2, gl.FLOAT, false, EDGE_STRIDE, joinedOffset);
    gl.enableVertexAttribArray(ATTR.joined);
    this.drawSegments(values.length / EDGE_SEGMENT_VALUES);
    gl.disableVertexAttribArray(ATTR.joined);
  }

  // Points each attribute of locs at a sample of series, from sample on.
  private bindSamples(series: Series, locs: number[], sample: number): void {
    const { gl } = this.renderCtx;
    const { glDataType } = series;
    const density = glDataType.density.valueOf();
    gl.bindBuffer(gl.ARRAY_BUFFER, series.glBuffer);
    locs.forEach((loc, i) => {
      const offset = (sample + i) * density;
      if (glDataType.equals(DataType.UINT8))
        gl.vertexAttribIPointer(loc, 1, gl.UNSIGNED_BYTE, density, offset);
      else gl.vertexAttribPointer(loc, 1, gl.FLOAT, false, density, offset);
    });
  }

  private drawSegments(count: number): void {
    const { gl, stats } = this.renderCtx;
    gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, CORNER_COUNT, count);
    stats.addDraw(CORNER_COUNT * count);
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

  /** The pass that the line draws in: raised lines draw over the others. */
  get passes(): readonly render.Pass[] {
    return this.state.raised ? RAISED_PASSES : PLAIN_PASSES;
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

  xBounds(): DataBounds {
    const x = this.internal.xTelem.value();
    const b = x.data[0];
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
    const { xTelem, yTelem } = this.internal;
    const { shift } = this;
    const xWindow = {
      lower: axisWindow.lower + shift,
      upper: axisWindow.upper + shift,
    };
    const valueProps = { extremesKept: true, bounds: xWindow };
    const y = yTelem.value(valueProps);
    const [b, yData] = y.data;
    if (!bounds.isFinite(xWindow)) return { bounds: b, loading: isLoading(y) };
    const x = xTelem.value(valueProps);
    return {
      bounds: pair.windowBounds(
        x.data[1],
        yData,
        xWindow,
        DEFAULT_OVERLAP_THRESHOLD,
        b,
      ),
      loading: isLoading(x) || isLoading(y),
    };
  }

  findByXValue(props: LineProps, axisTarget: number): FindResult {
    const { xTelem, yTelem } = this.internal;
    const { shift } = this;
    const target = axisTarget + shift;
    const absolute = this.absolute(props);
    const span = absolute.span ?? bounds.INFINITE;
    const valueProps = this.read(view(absolute), span);
    const [xBounds, xData] = xTelem.value(valueProps).data;
    let [index, series] = [-1, -1];
    xData.series.find((x, i) => {
      const v = x.binarySearch(target);
      // The returned value gives us the insert position, so anything that is not
      // a valid index is not a valid value.
      const valid = v >= 0 && v < x.length;
      if (valid) [index, series] = [v, i];
      return valid;
    });
    // A target past every sample takes the last one, and reaches decides.
    if (index === -1) {
      series = xData.series.findLastIndex((x) => x.length > 0);
      if (series !== -1) index = xData.series[series].length - 1;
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
    const [, yData] = yTelem.value(valueProps).data;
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

  /**
   * Reads the sources over the view of ctx and reduces their samples to what the line
   * draws. The reads can start a fetch.
   */
  layout(ctx: LayoutContext): Layout {
    const { internal: i } = this;
    const props = this.absolute(ctx);
    const span = props.span ?? bounds.INFINITE;
    const none = { props, ops: [] };
    if (!this.state.visible) {
      i.loadingState = undefined;
      i.drawn = [];
      return none;
    }
    const { xTelem, yTelem, reducer } = i;
    const { groupsPerColumn, loadingHidden } = this.state;
    const v = view(props);
    const valueProps = this.read(v, span);
    const x = xTelem.value(valueProps);
    const y = yTelem.value(valueProps);
    // A line whose span holds no time draws nothing, as when another line of its group
    // draws all of its window. Its sources still read the span, so they fetch no tiles.
    if (!(span.lower < span.upper)) {
      i.loadingState = undefined;
      i.drawn = [];
      return none;
    }
    i.xBounds = x.data[0];
    i.loadingState = loadingState(x, y, i.loaded === true, loadingHidden);
    if (!isLoading(x) && !isLoading(y)) i.loaded = true;
    // Full-resolution data reduces with the aggregation of the source's reduced reads.
    i.aggregation = y.aggregation ?? DEFAULT_AGGREGATION;
    // A gap in a source that has not loaded can hold samples not yet read.
    const complete = x.status.variant === "success" && y.status.variant === "success";
    const full = buildDrawOperations(
      x.data[1],
      y.data[1],
      DEFAULT_OVERLAP_THRESHOLD,
      complete ? y.stretches : undefined,
    );
    const size = reduce.groupSize(full, v, groupsPerColumn, i.aggregation, i.groupSize);
    i.groupSize = size;
    const cut =
      x.sorted === true && bounds.isFinite(v.bounds)
        ? reduce.inView(full, v.bounds, size)
        : full;
    const ops = reducer.reduce(cut, i.aggregation, size);
    i.drawn = ops;
    return { props, ops };
  }

  /** Draws the reduced samples of layout on the GL canvas. */
  draw({ props, ops }: Layout): void {
    if (ops.length === 0) return;
    const { lineCtx: ctx } = this.internal;
    const { dataToDecimalScale } = props;
    const span = props.span ?? bounds.INFINITE;
    // An op too short to draw from its series, such as the tail of a live line, draws
    // only edge segments, so its series need no GL buffer.
    const fromSeries = ops.filter(({ count }) => count >= MIN_SERIES_RUN);
    fromSeries.forEach(({ x, y }) => {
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
    const { gl } = ctx.renderCtx;
    try {
      gl.enable(gl.BLEND);
      gl.blendEquation(gl.FUNC_ADD);
      gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
      const regionScale = ctx.renderCtx.scaleRegion(props.region);
      // The edge segments and the samples at the ends of each run take their places in
      // clip space on the CPU, in float64.
      const place: Place = {
        pos: (sample) => regionScale.pos(dataToDecimalScale.pos(sample)),
      };
      const region = regionScale.transform;
      // Each op draws with the program of its y GL data type, one pass per type.
      for (let i = 0; i < fromSeries.length; i++) {
        const dt = fromSeries[i].y.glDataType;
        let drawn = false;
        for (let j = 0; j < i && !drawn; j++)
          drawn = fromSeries[j].y.glDataType.equals(dt);
        if (!drawn)
          this.drawPass(ctx, fromSeries, dt, dataToDecimalScale, region, place);
      }
      const edges = edgeSegments(chain(ops), place);
      if (edges.length > 0) {
        const edgeProg = ctx.getProgram(DataType.FLOAT32);
        const clearEdgeProg = edgeProg.setAsActive();
        edgeProg.bindState(this.state, this.internal.background);
        edgeProg.segments(edges);
        clearEdgeProg();
      }
    } finally {
      gl.bindVertexArray(null);
      gl.disable(gl.BLEND);
      clearClip?.();
    }
  }

  // Draws the ops whose y data has the GL data type dt.
  private drawPass(
    ctx: Context,
    ops: DrawOperation[],
    dt: DataType,
    dataToDecimalScale: scale.XY,
    region: scale.XYTransformT,
    place: Place,
  ): void {
    const prog = ctx.getProgram(dt);
    const clearProg = prog.setAsActive();
    prog.bindState(this.state, this.internal.background);
    for (let i = 0; i < ops.length; i++) {
      const op = ops[i];
      if (!op.y.glDataType.equals(dt)) continue;
      prog.bindScale(offsetScale(dataToDecimalScale, op).transform, region);
      prog.draw(op, place);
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
    const first = Math.max(0, x.binarySearch(span.lower) - xOffset);
    const end = Math.min(count, x.binarySearch(span.upper) - xOffset);
    const after = bounds.clamp(
      { lower: first, upper: end },
      x.binarySearch(target) - xOffset,
    );
    for (const i of [after - 1, after]) {
      if (i < first || i >= end) continue;
      const d = Math.abs(Number(x.at(xOffset + i, true)) - target);
      if (Number.isNaN(d) || d >= distance) continue;
      found = [op, i];
      distance = d;
    }
  }
  return found;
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
  { dataToDecimalScale: { x: scale }, region }: LineProps,
  xBounds: bounds.Bounds,
  target: number,
  x: number,
): boolean => {
  if (target >= xBounds.lower && target <= xBounds.upper) return true;
  const pixels = Math.abs(scale.pos(x) - scale.pos(target)) * box.width(region);
  return pixels <= HOVER_DISTANCE;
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
