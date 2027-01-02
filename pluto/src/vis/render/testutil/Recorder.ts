// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type border, box, type destructor, scale, xy } from "@synnaxlabs/x";

import { text } from "@/text/aether";
import { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";

/** A single recorded canvas method call or property assignment. */
export interface Call {
  op: string;
  args: unknown[];
}

/** Return values for the canvas methods that callers read a result from. Everything
 * else records and returns undefined. */
const PASSTHROUGH: Record<string, unknown> = {
  measureText: { width: 8 },
  getImageData: { data: new Uint8ClampedArray() },
  // WebGL handles and statuses, so programs compile and link against the recording.
  createProgram: {},
  createShader: {},
  createBuffer: {},
  createVertexArray: {},
  getShaderParameter: true,
  getProgramParameter: true,
  getUniformLocation: {},
  getAttribLocation: 0,
};

/** Style/state properties seeded so reads before a write return canvas-shaped defaults
 * instead of a recording stub. Mirrors the defaults a real 2D context exposes. */
const STYLE_DEFAULTS: Record<string, unknown> = {
  fillStyle: "#000000",
  strokeStyle: "#000000",
  lineWidth: 1,
  lineCap: "butt",
  lineJoin: "miter",
  lineDashOffset: 0,
  globalAlpha: 1,
  font: "",
  textAlign: "start",
  textBaseline: "alphabetic",
};

/** A canvas context that records every method call and property assignment in
 * {@link calls}, in encounter order. It stands in for a raw 2D or WebGL context. */
export interface RecordedContext {
  /** Recorded method calls and property sets, in encounter order. */
  calls: Call[];
  /** Records the call and returns a gradient that records each stop added to it. */
  createLinearGradient(x0: number, y0: number, x1: number, y1: number): CanvasGradient;
  /** Records the call and returns a gradient that records each stop added to it. */
  createConicGradient(startAngle: number, x: number, y: number): CanvasGradient;
  [op: string]: unknown;
}

/** @returns a context that records every call made on it. */
const recordContext = (width = 800, height = 600): RecordedContext => {
  const calls: Call[] = [];
  const recordGradient =
    (op: string) =>
    (...args: number[]): CanvasGradient => {
      calls.push({ op, args });
      return {
        addColorStop: (...stop: unknown[]) =>
          calls.push({ op: "addColorStop", args: stop }),
      };
    };
  const target: Record<string, unknown> = {
    canvas: { width, height },
    calls,
    createLinearGradient: recordGradient("createLinearGradient"),
    createConicGradient: recordGradient("createConicGradient"),
    ...STYLE_DEFAULTS,
  };
  const handler: ProxyHandler<Record<string, unknown>> = {
    get(t, prop) {
      if (typeof prop !== "string") return undefined;
      if (prop in t) return t[prop];
      const fn = (...args: unknown[]): unknown => {
        calls.push({ op: prop, args });
        return PASSTHROUGH[prop];
      };
      t[prop] = fn;
      return fn;
    },
    set(t, prop, value) {
      if (typeof prop !== "string") return false;
      calls.push({ op: `set:${prop}`, args: [value] });
      t[prop] = value;
      return true;
    },
  };
  return new Proxy(target, handler) as unknown as RecordedContext;
};

/** Width of each character the recorder measures, in pixels. */
export const GLYPH_WIDTH = 8;
/** Height of the text that the recorder measures, in pixels. Empty text has none. */
export const TEXT_HEIGHT = 12;
const ASCENT = 9;

/**
 * @returns a measure context that gives each character {@link GLYPH_WIDTH}. Like a
 * canvas, it gives empty text no ink box.
 */
const createMeasureContext = (): text.MeasureContext => ({
  font: "",
  textBaseline: "alphabetic",
  measureText: (value: string) =>
    ({
      width: value.length * GLYPH_WIDTH,
      actualBoundingBoxLeft: 0,
      actualBoundingBoxRight: value.length * GLYPH_WIDTH,
      actualBoundingBoxAscent: value.length > 0 ? ASCENT : 0,
      actualBoundingBoxDescent: value.length > 0 ? TEXT_HEIGHT - ASCENT : 0,
    }) as TextMetrics,
});

/** A `draw2d.Canvas` that draws on a {@link RecordedContext}. Shapes record the calls
 * they make on the context. Text and scissors record one call each, so a spec sees
 * them whole: `fillText` with its options, which never reaches an atlas. */
export class RecordingCanvas extends draw2d.Canvas {
  /** The context the canvas draws on. */
  readonly raw: RecordedContext;
  /** Recorded method calls and property sets, in encounter order. */
  readonly calls: Call[];

  constructor(texts: text.Service, raw: RecordedContext = recordContext()) {
    super(raw as unknown as OffscreenCanvasRenderingContext2D, texts);
    this.raw = raw;
    this.calls = raw.calls;
  }

  override fillText(
    value: string,
    x: number,
    y: number,
    options: draw2d.FillTextOptions = {},
  ): void {
    this.calls.push({ op: "fillText", args: [value, x, y, options] });
  }

  override scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    radius?: border.CrudeRadius,
  ): destructor.Destructor {
    this.calls.push({ op: "scissor", args: [region, overScan, radius] });
    return () => {};
  }

  override clipPath(d: string, origin: xy.XY = xy.ZERO): destructor.Destructor {
    this.calls.push({ op: "clipPath", args: [d, origin] });
    return () => {};
  }

  override clip(boxes: readonly box.Box[]): destructor.Destructor {
    this.calls.push({ op: "clip", args: [boxes] });
    return () => {};
  }
}

/** A single `scissor()` call recorded on the recorder. */
export interface ScissorCall {
  region: box.Box;
  overScan: xy.XY;
  canvases: render.CanvasVariant[];
}

/** A single `loop.set()` call recorded on the recorder. */
export interface LoopCall {
  args: [render.Request];
}

/** Duck-typed render context that records every component-visible call.
 *
 * Pass as the `render` option to `renderAether` (or `render`) to make a component under
 * test see this recorder as its `render.Context`. The 2D canvases are themselves
 * recording drawing surfaces, so components that draw work unchanged;
 * recorded data is available on the recorder for assertion afterward. */
export class Recorder {
  /** Measures each character as {@link GLYPH_WIDTH} wide, and text as
   * {@link TEXT_HEIGHT} tall, unless the constructor took another measure context. */
  readonly text: text.Service;
  readonly upper2d: RecordingCanvas;
  readonly overlay2d: RecordingCanvas;
  readonly lower2d: RecordingCanvas;
  readonly gl: RecordedContext;

  /** Calls to `Recorder.scissor` in encounter order. */
  readonly scissorCalls: ScissorCall[] = [];
  /** Calls to `Recorder.loop.set` in encounter order. */
  readonly loopCalls: LoopCall[] = [];
  /** The keys passed to `Recorder.loop.remove`, in encounter order. */
  readonly removeCalls: string[] = [];

  region: box.Box = box.ZERO;
  dpr: number = 1;
  /** Incremented by {@link restore}. */
  generation: number = 0;
  /** Records what components count while on. */
  readonly stats = new render.Stats();
  private readonly restoreHandlers = new Set<() => void>();
  private readonly restore2DHandlers = new Set<() => void>();

  readonly loop = {
    set: (req: render.Request): void => {
      this.loopCalls.push({ args: [req] });
    },
    remove: (key: string): void => {
      this.removeCalls.push(key);
    },
  };

  /**
   * Runs the render of the last loop request whose key starts with prefix, as the loop
   * does: inside the damage of the request in its region, or in its whole region when
   * it has no damage. A request whose damage misses its region does not draw.
   * @throws if no request has such a key.
   */
  renderLast(prefix: string): void {
    const req = this.loopCalls.findLast(({ args: [r] }) => r.key.startsWith(prefix));
    if (req == null)
      throw new Error(`no render request with a key that starts with ${prefix}`);
    const { region, damage } = req.args[0];
    const inside =
      damage == null
        ? [region]
        : damage()
            .map((b) => box.intersection(b, region))
            .filter((b) => !box.areaIsZero(b));
    if (inside.length > 0) req.args[0].render(inside);
  }

  /** The GL data of each series. */
  readonly glData = new render.GLData();
  /**
   * Buffers series data on {@link gl}, and counts each buffer in {@link stats}. Each
   * call reads the current gl, so a spec can replace gl.
   */
  readonly buffers: render.Buffers;

  /** The recorder as a render context, for code that runs outside an Aether tree. */
  get context(): render.Context {
    return this as unknown as render.Context;
  }

  /** @param newMeasureContext - Makes the context that {@link text} measures with. */
  constructor(newMeasureContext: () => text.MeasureContext = createMeasureContext) {
    this.text = new text.Service(newMeasureContext);
    this.upper2d = new RecordingCanvas(this.text);
    this.overlay2d = new RecordingCanvas(this.text);
    this.lower2d = new RecordingCanvas(this.text);
    this.gl = recordContext();
    const gl = new Proxy({} as WebGL2RenderingContext, {
      get: (_, prop) => Reflect.get(this.gl, prop),
    });
    this.buffers = new render.Buffers(
      render.createCountedGL(this.stats, gl),
      () => this.generation,
      this.glData,
    );
  }

  onRestore(f: () => void): destructor.Destructor {
    this.restoreHandlers.add(f);
    return () => {
      this.restoreHandlers.delete(f);
    };
  }

  on2DRestore(f: () => void): destructor.Destructor {
    this.restore2DHandlers.add(f);
    return () => {
      this.restore2DHandlers.delete(f);
    };
  }

  /** Stands in for the start of a restore: calls every function passed to
   * {@link on2DRestore}. */
  restore2D(): void {
    for (const f of this.restore2DHandlers) f();
  }

  /** Stands in for a restore of the WebGL context: calls {@link restore2D}, increments
   * the generation, and calls every function passed to {@link onRestore}. */
  restore(): void {
    this.restore2D();
    this.generation++;
    for (const f of this.restoreHandlers) f();
  }

  /** Resets every recording — the per-canvas calls and the scissor and loop lists.
   * Region and dpr are left as-is. Use between phases of a test when you only care
   * about calls made since `clear`. */
  clear(): void {
    this.upper2d.calls.length = 0;
    this.overlay2d.calls.length = 0;
    this.lower2d.calls.length = 0;
    this.gl.calls.length = 0;
    this.scissorCalls.length = 0;
    this.loopCalls.length = 0;
    this.removeCalls.length = 0;
  }

  scissor(
    region: box.Box,
    overScan: xy.XY = xy.ZERO,
    canvases: render.CanvasVariant[] = ["overlay2d", "upper2d", "lower2d", "gl"],
  ): destructor.Destructor {
    this.scissorCalls.push({ region, overScan, canvases });
    return () => {};
  }

  resize(region: box.Box, dpr: number): void {
    this.region = region;
    this.dpr = dpr;
  }

  get aspect(): number {
    return box.aspect(this.region);
  }

  scaleRegion(_b: box.Box): scale.XY {
    return new scale.XY(scale.Transform.IDENTITY, scale.Transform.IDENTITY);
  }
}
