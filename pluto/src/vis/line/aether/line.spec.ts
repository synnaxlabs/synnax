// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, status } from "@synnaxlabs/client";
import { createTestClient, newStoredChannel } from "@synnaxlabs/client/testutil";
import {
  bounds,
  box,
  color,
  type CrudeTimeRange,
  DataType,
  dynamicWindow,
  math,
  MultiSeries,
  scale,
  Series,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
  xy,
} from "@synnaxlabs/x";
import {
  afterAll,
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { pair } from "@/vis/line/aether/pair";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

describe("line", () => {
  // The attribute locations of the line programs for the x and y of the start and end
  // samples of a segment.
  const LOC = { x0: 1, x1: 2, y0: 3, y1: 4 };
  // A bridge holds four float32 values.
  const BRIDGE_STRIDE = 16;
  const isDraw = (c: { op: string }): boolean => c.op === "drawArraysInstanced";
  const isPointer = (c: { op: string }): boolean =>
    c.op === "vertexAttribPointer" || c.op === "vertexAttribIPointer";

  interface Pointer {
    buffer: unknown;
    type: number;
    stride: number;
    offset: number;
  }

  interface Draw {
    args: unknown[];
    pointers: Map<number, Pointer>;
    // The bytes of each buffer at the draw, by the buffer.
    sizes: Map<unknown, number>;
  }

  // drawsOf returns each instanced draw with the attribute pointers it reads.
  const drawsOf = (calls: canvasTest.RecordingGL["calls"]): Draw[] => {
    const pointers = new Map<number, Pointer>();
    const sizes = new Map<unknown, number>();
    const draws: Draw[] = [];
    let bound: unknown = null;
    for (const c of calls)
      if (c.op === "bindBuffer") bound = c.args[1];
      else if (c.op === "bufferData") {
        const data = c.args[1];
        sizes.set(
          bound,
          typeof data === "number" ? data : (data as ArrayBuffer).byteLength,
        );
      } else if (isPointer(c)) {
        const integer = c.op === "vertexAttribIPointer";
        pointers.set(Number(c.args[0]), {
          buffer: bound,
          type: Number(c.args[2]),
          stride: Number(c.args[integer ? 3 : 4]),
          offset: Number(c.args[integer ? 4 : 5]),
        });
      } else if (isDraw(c))
        draws.push({
          args: c.args,
          pointers: new Map(pointers),
          sizes: new Map(sizes),
        });

    return draws;
  };

  const isBridge = (d: Draw): boolean =>
    d.pointers.get(LOC.x0)?.stride === BRIDGE_STRIDE;

  describe("Line", () => {
    const series = (
      data: number[],
      alignment: bigint,
      timeRange: CrudeTimeRange,
    ): Series =>
      new Series({
        data: new Float32Array(data),
        dataType: DataType.FLOAT32,
        alignment,
        timeRange: new TimeRange(timeRange.start, timeRange.end),
      });

    const createSource = (data: Series[]) =>
      telemTest.source<[bounds.Bounds, MultiSeries]>([
        bounds.union(data.map((s) => s.bounds)),
        new MultiSeries(data),
      ]);

    const sourceSpec = (
      source: telemTest.TestSource<[bounds.Bounds, MultiSeries]>,
    ): telem.SeriesSourceSpec => ({
      type: telemTest.TestSource.TYPE,
      props: { testId: source.id },
      variant: "source",
      valueType: "series",
    });

    const PROPS: line.LineProps = {
      region: box.construct(0, 0, 800, 600),
      dataToDecimalScale: scale.XY.IDENTITY,
    };

    const mount = (
      x: Series[],
      y: Series[],
      state: Partial<line.State> = {},
      glReturns: Record<string, () => unknown> = {},
    ) => {
      const { gl, calls } = canvasTest.createGL(glReturns);
      const xSource = createSource(x);
      const ySource = createSource(y);
      const recorder = canvasTest.record();
      (recorder as { gl: unknown }).gl = gl;
      recorder.resize(PROPS.region, 1);
      const h = renderAether(lineTest.Host, {
        state: {},
        render: recorder,
        registry: { [line.Line.TYPE]: line.Line },
        children: {
          line: {
            type: line.Line.TYPE,
            state: {
              x: sourceSpec(xSource),
              y: sourceSpec(ySource),
              color: color.construct("#ff0000"),
              ...state,
            },
          },
        },
      });
      const draws = (): Draw[] => drawsOf(calls);
      // Each run of samples the line draws from its series, as its first x sample and
      // its sample count.
      const runs = (): [number, number][] =>
        draws()
          .filter((d) => !isBridge(d))
          .map(({ args, pointers }) => {
            const x0 = pointers.get(LOC.x0);
            if (x0 == null) throw new Error("a draw read no x");
            return [x0.offset / x0.stride, Number(args[3]) + 1];
          });
      // The segment count of each draw of bridges.
      const bridges = (): number[] =>
        draws()
          .filter(isBridge)
          .map(({ args }) => Number(args[3]));
      const remove = () => h.deleteChild("line");
      const component = h.child<line.Line>("line");
      const update = (next: Partial<line.State>) =>
        h.setChildState("line", line.Line.TYPE, { ...component.state, ...next });
      const hide = () => update({ visible: false });
      return {
        line: component,
        recorder,
        calls,
        draws,
        runs,
        bridges,
        remove,
        update,
        hide,
        xSource,
        ySource,
      };
    };

    const X1 = series([0, 1, 2], 0n, { start: 0, end: 100 });
    const Y1 = series([10, 20, 30], 0n, { start: 0, end: 100 });
    const X2 = series([5, 6], 10n, { start: 100, end: 200 });
    const Y2 = series([40, 50], 10n, { start: 100, end: 200 });
    const U8 = new Series({
      data: new Uint8Array([40, 50]),
      dataType: DataType.UINT8,
      alignment: 10n,
      timeRange: new TimeRange(100, 200),
    });

    it("should lay out its draw operations and make no draw call", () => {
      const m = mount([X1], [Y1]);
      const layout = m.line.layout({ ...PROPS, canvases: ["gl"], pointer: null });
      expect(layout.ops).not.toHaveLength(0);
      expect(m.draws()).toEqual([]);
    });

    it("should keep what it lays out only once the frame draws", () => {
      const m = mount([X1], [Y1]);
      m.ySource.status = telem.LOADING_STATUS;
      const layout = m.line.layout({ ...PROPS, canvases: ["gl"], pointer: null });
      expect(m.line.fetching).toBe(false);
      expect(m.line.findDrawnByXValue(PROPS, 1).value.x).toBeNaN();
      expect(m.line.findDrawnByXValue(PROPS, 1, layout).value.x).toBe(1);
      m.line.afterDraw(layout);
      expect(m.line.fetching).toBe(true);
      expect(m.line.findDrawnByXValue(PROPS, 1).value.x).toBe(1);
    });

    describe("near", () => {
      const X3 = series([5, 6], 10n, { start: 150, end: 200 });
      const Y3 = series([40, 50], 10n, { start: 150, end: 200 });

      it("should be near a target that its stroke crosses", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        lineTest.frame(m.line, PROPS);
        expect(m.line.findDrawnByXValue(PROPS, 1.5).near).toBe(true);
        expect(m.line.findDrawnByXValue(PROPS, 3.5).near).toBe(true);
      });

      it("should be near a target in a gap only within the hover distance", () => {
        const m = mount([X1, X3], [Y1, Y3]);
        lineTest.frame(m.line, PROPS);
        expect(m.line.findDrawnByXValue(PROPS, 3.5).near).toBe(false);
        // 0.01 across an 800 px region is 8 px.
        expect(m.line.findDrawnByXValue(PROPS, 2.01).near).toBe(true);
      });
    });

    it("should lay out no draw operations while hidden", () => {
      const m = mount([X1], [Y1], { visible: false });
      const layout = m.line.layout({ ...PROPS, canvases: ["gl"], pointer: null });
      expect(layout.ops).toEqual([]);
    });

    it("should keep a source that takes the props of a new spec in place", () => {
      const m = mount([X1], [Y1]);
      lineTest.frame(m.line, PROPS);
      const cleanup = vi.spyOn(m.xSource, "cleanup");
      const x = sourceSpec(m.xSource);
      m.update({ x: { ...x, props: { ...x.props, window: 1 } } });
      lineTest.frame(m.line, PROPS);
      expect(cleanup).not.toHaveBeenCalled();
    });

    it("should pass the x range the region shows to its sources", () => {
      const m = mount([X1], [Y1]);
      const values = [vi.spyOn(m.xSource, "value"), vi.spyOn(m.ySource, "value")];
      const x = scale.Transform.scale<number>(100, 300).scale(0, 1);
      const props: line.LineProps = { ...PROPS, dataToDecimalScale: new scale.XY(x) };
      lineTest.frame(m.line, props);
      m.line.findByXValue(props, 1);
      const read = { bounds: { lower: 100, upper: 300 }, span: bounds.INFINITE };
      values.forEach((value) => expect(value.mock.calls).toEqual([[read], [read]]));
    });

    describe("span", () => {
      // The x values 0 to 2 fill the region from left to right.
      const x = scale.Transform.scale<number>(0, 2).scale(0, 1);
      const spanned = (span: bounds.Bounds): line.LineProps => ({
        ...PROPS,
        dataToDecimalScale: new scale.XY(x),
        span,
      });

      it("should pass its span to its sources", () => {
        const m = mount([X1], [Y1]);
        const value = vi.spyOn(m.xSource, "value");
        const span = { lower: -Infinity, upper: 1 };
        lineTest.frame(m.line, spanned(span));
        expect(value.mock.calls[0][0]?.span).toEqual(span);
      });

      it("should clip its draw to its span", () => {
        const m = mount([X1], [Y1]);
        lineTest.frame(m.line, spanned({ lower: -Infinity, upper: 1 }));
        expect(m.recorder.scissorCalls).toEqual([
          {
            region: box.construct({ x: 0, y: 0 }, { x: 400, y: 600 }),
            overScan: xy.ZERO,
            canvases: ["gl"],
          },
        ]);
        expect(m.draws().length).toBeGreaterThan(0);
      });

      it("should clear its clip when a draw throws", () => {
        const m = mount(
          [X1],
          [Y1],
          {},
          {
            drawArraysInstanced: () => {
              throw new Error("draw failed");
            },
          },
        );
        const clear = vi.fn();
        vi.spyOn(m.recorder, "scissor").mockReturnValue(clear);
        expect(() =>
          lineTest.frame(m.line, spanned({ lower: -Infinity, upper: 1 })),
        ).toThrow("draw failed");
        expect(clear).toHaveBeenCalledOnce();
      });

      it("should not clip a line that spans every value", () => {
        const m = mount([X1], [Y1]);
        lineTest.frame(m.line, spanned(bounds.INFINITE));
        expect(m.recorder.scissorCalls).toEqual([]);
      });

      it("should draw nothing but read its span when its span holds no time", () => {
        const m = mount([X1], [Y1]);
        const value = vi.spyOn(m.xSource, "value");
        const span = { lower: 1, upper: 1 };
        lineTest.frame(m.line, spanned(span));
        expect(m.draws()).toEqual([]);
        expect(value.mock.calls[0][0]?.span).toEqual(span);
        expect(m.line.loading).toBe(false);
      });

      it("should find no drawn point for a target outside its span", () => {
        const m = mount([X1], [Y1]);
        const props = spanned({ lower: -Infinity, upper: 1.5 });
        lineTest.frame(m.line, props);
        expect(m.line.findDrawnByXValue(props, 1.6).value.x).toBeNaN();
      });

      it("should find the nearest drawn point inside its span", () => {
        const m = mount([X1], [Y1]);
        const props = spanned({ lower: -Infinity, upper: 1.5 });
        lineTest.frame(m.line, props);
        expect(m.line.findDrawnByXValue(props, 1.4).value.x).toBe(1);
      });

      it("should find no point for a target outside its span", () => {
        const m = mount([X1], [Y1]);
        const props = spanned({ lower: 0.5, upper: Infinity });
        expect(m.line.findByXValue(props, 0.2).value.x).toBeNaN();
      });
    });

    describe("zoom settle", () => {
      beforeEach(() => {
        vi.useFakeTimers();
      });

      afterEach(() => {
        vi.useRealTimers();
      });

      const showing = (lower: number, upper: number): line.LineProps => ({
        ...PROPS,
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(lower, upper).scale(0, 1),
        ),
      });

      const mountSpied = (state: Partial<line.State> = {}) => {
        const m = mount([X1], [Y1], state);
        const value = vi.spyOn(m.ySource, "value");
        const lastPoints = (): number | undefined =>
          value.mock.calls.at(-1)?.[0]?.points;
        return { ...m, lastPoints };
      };

      const settled = (state: Partial<line.State> = {}) => {
        const m = mountSpied(state);
        lineTest.frame(m.line, showing(100, 300));
        vi.advanceTimersByTime(150);
        lineTest.frame(m.line, showing(100, 300));
        return m;
      };

      it("should give its sources points once a zoom holds", () => {
        const m = mountSpied();
        lineTest.frame(m.line, showing(100, 300));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(149);
        lineTest.frame(m.line, showing(100, 300));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(1);
        lineTest.frame(m.line, showing(100, 300));
        expect(m.lastPoints()).toBe(800);
      });

      it("should give its sources points for a pan at once", () => {
        const m = settled();
        lineTest.frame(m.line, showing(200, 400));
        expect(m.lastPoints()).toBe(800);
      });

      it("should wait again for a zoom to hold", () => {
        const m = settled();
        lineTest.frame(m.line, showing(100, 150));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(150);
        lineTest.frame(m.line, showing(100, 150));
        expect(m.lastPoints()).toBe(800);
      });

      it("should size points by the y aggregation and groups per column", () => {
        const m = mountSpied({ groupsPerColumn: 1 });
        m.ySource.aggregation = "average";
        lineTest.frame(m.line, showing(100, 300));
        vi.advanceTimersByTime(150);
        lineTest.frame(m.line, showing(100, 300));
        expect(m.lastPoints()).toBe(800);
        const coarse = settled({ groupsPerColumn: 1 / 4 });
        expect(coarse.lastPoints()).toBe(400);
      });

      it("should start its settle timer once the frame of a new zoom draws", () => {
        const m = mountSpied();
        const ctx = { ...showing(100, 300), canvases: ["gl" as const], pointer: null };
        const layout = m.line.layout(ctx);
        expect(vi.getTimerCount()).toBe(0);
        m.line.afterDraw(layout);
        expect(vi.getTimerCount()).toBe(1);
      });

      it("should start no settle timer to find a value", () => {
        const m = mountSpied();
        m.line.findByXValue(showing(100, 300), 150);
        expect(vi.getTimerCount()).toBe(0);
      });

      it("should stop its settle timer when deleted", () => {
        const m = mountSpied();
        lineTest.frame(m.line, showing(100, 300));
        expect(vi.getTimerCount()).toBe(1);
        m.remove();
        expect(vi.getTimerCount()).toBe(0);
      });
    });

    it("should read its bounds across the x window with every extreme kept", () => {
      const m = mount([X1], [Y1]);
      const values = [vi.spyOn(m.xSource, "value"), vi.spyOn(m.ySource, "value")];
      const xWindow = { lower: 0, upper: 2 };
      expect(m.line.yBounds(xWindow)).toEqual({
        bounds: { lower: 10, upper: 30 },
        loading: false,
      });
      values.forEach((value) =>
        expect(value.mock.calls).toEqual([[{ extremesKept: true, bounds: xWindow }]]),
      );
    });

    it("should report its bounds as loading while a source they read loads", () => {
      const m = mount([X1], [Y1]);
      m.xSource.status = telem.LOADING_STATUS;
      expect(m.line.xBounds().loading).toBe(true);
      expect(m.line.yBounds({ lower: 0, upper: 2 }).loading).toBe(true);
      expect(m.line.yBounds(bounds.INFINITE).loading).toBe(false);
    });

    describe("loading", () => {
      it("should report loading while a source loads with no data", () => {
        const m = mount([X1], []);
        m.ySource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report fetching while a source loads and data draws", () => {
        const m = mount([X1], [Y1]);
        m.xSource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, true]);
      });

      it("should report neither while it has no data and hides loading", () => {
        const m = mount([X1], [], { loadingHidden: true });
        m.ySource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report fetching for a load after the first, with no data", () => {
        const m = mount([X1], []);
        lineTest.frame(m.line, PROPS);
        m.ySource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, true]);
      });

      it("should report loading for the first load of a new source", () => {
        const m = mount([X1], []);
        lineTest.frame(m.line, PROPS);
        const y = createSource([]);
        y.status = telem.LOADING_STATUS;
        m.update({ y: sourceSpec(y) });
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report loading for the first load of a spec a source takes in place", () => {
        const m = mount([X1], []);
        lineTest.frame(m.line, PROPS);
        const y = sourceSpec(m.ySource);
        m.ySource.status = telem.LOADING_STATUS;
        m.update({ y: { ...y, props: { ...y.props, window: 1 } } });
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report neither once its sources leave loading", () => {
        const m = mount([X1], []);
        m.ySource.status = status.create({ variant: "error", message: "failed" });
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report neither while hidden", () => {
        const m = mount([X1], []);
        m.ySource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        m.hide();
        lineTest.frame(m.line, PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report the state of its last render without a read", () => {
        const m = mount([X1], []);
        m.ySource.status = telem.LOADING_STATUS;
        lineTest.frame(m.line, PROPS);
        const values = [vi.spyOn(m.xSource, "value"), vi.spyOn(m.ySource, "value")];
        m.ySource.status = telem.SUCCESS_STATUS;
        expect(m.line.loading).toBe(true);
        values.forEach((value) => expect(value).not.toHaveBeenCalled());
      });
    });

    describe("render", () => {
      it("should count each draw and its vertices while stats are on", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        m.recorder.stats.enabled = true;
        const from = m.calls.length;
        lineTest.frame(m.line, PROPS);
        const calls = m.calls.slice(from);
        const drawn = calls.filter(isDraw);
        const vertices = drawn.reduce(
          (n, c) => n + Number(c.args[2]) * Number(c.args[3]),
          0,
        );
        const { outside } = m.recorder.stats.read();
        expect(outside).toMatchObject({
          draws: drawn.length,
          vertices,
          uploads: calls.filter((c) => c.op === "bufferData").length,
          created: calls.filter((c) => c.op === "createBuffer").length,
        });
      });

      it("should draw one quad per segment of each finite run", () => {
        const m = mount([X1], [Y1]);
        lineTest.frame(m.line, PROPS);
        expect(m.draws().map((d) => d.args)).toEqual([
          [canvasTest.GL_ENUMS.TRIANGLE_STRIP, 0, 4, 2],
        ]);
        expect(m.runs()).toEqual([[0, 3]]);
      });

      it("should point the end of each segment one sample after its start", () => {
        const m = mount([X1, X2], [Y1, U8]);
        lineTest.frame(m.line, PROPS);
        const ends = m
          .draws()
          .filter((d) => !isBridge(d))
          .flatMap(({ pointers }) => [
            [LOC.x0, LOC.x1].map((loc) => pointers.get(loc)),
            [LOC.y0, LOC.y1].map((loc) => pointers.get(loc)),
          ]);
        expect(ends).toHaveLength(4);
        for (const [start, end] of ends) {
          expect(end?.buffer).toBe(start?.buffer);
          expect(end?.offset).toBe((start?.offset ?? NaN) + (start?.stride ?? NaN));
        }
        expect(ends[3][0]?.type).toBe(canvasTest.GL_ENUMS.UNSIGNED_BYTE);
      });

      it("should draw a bridge between the runs of two domains", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        lineTest.frame(m.line, PROPS);
        expect(m.runs()).toEqual([
          [0, 3],
          [0, 2],
        ]);
        expect(m.bridges()).toEqual([1]);
        const upload = m.calls.filter((c) => c.op === "bufferData").at(-1);
        expect(Array.from(upload?.args[1] as Float32Array)).toEqual([2, 30, 5, 40]);
        const bridge = m.draws().at(-1);
        expect(
          [LOC.x0, LOC.y0, LOC.x1, LOC.y1].map(
            (loc) => bridge?.pointers.get(loc)?.offset,
          ),
        ).toEqual([0, 4, 8, 12]);
      });

      it("should draw each run with the program of its y data type", () => {
        const m = mount([X1, X2], [Y1, U8]);
        lineTest.frame(m.line, PROPS);
        const programs = m.calls.flatMap((c, i) =>
          isDraw(c)
            ? [m.calls.slice(0, i).findLast((p) => p.op === "useProgram")?.args[0]]
            : [],
        );
        expect(programs).toHaveLength(3);
        expect(programs[0]).not.toBe(programs[1]);
        expect(m.bridges()).toEqual([1]);
      });

      it("should draw no bridge between two domains with time between them", () => {
        const late = { start: 200, end: 300 };
        const m = mount(
          [X1, series([5, 6], 10n, late)],
          [Y1, series([40, 50], 10n, late)],
        );
        lineTest.frame(m.line, PROPS);
        expect(m.bridges()).toEqual([]);
      });

      describe("one stretch with time between its domains", () => {
        const late = { start: 200, end: 300 };
        const mountStretch = () => {
          const m = mount(
            [X1, series([5, 6], 10n, late)],
            [Y1, series([40, 50], 10n, late)],
          );
          m.ySource.stretches = [1n, 1n];
          return m;
        };

        it("should draw a bridge between the runs of its domains", () => {
          const m = mountStretch();
          lineTest.frame(m.line, PROPS);
          expect(m.bridges()).toEqual([1]);
        });

        it.each([
          { name: "x", key: "xSource" },
          { name: "y", key: "ySource" },
        ] as const)("should draw no bridge while its $name source loads", ({ key }) => {
          const m = mountStretch();
          m[key].status = telem.LOADING_STATUS;
          lineTest.frame(m.line, PROPS);
          expect(m.bridges()).toEqual([]);
        });
      });

      const uniform = (
        m: ReturnType<typeof mount>,
        name: string,
      ): unknown[] | undefined =>
        m.calls.findLast((c) => (c.args[0] as { name?: string } | null)?.name === name)
          ?.args;

      it("should set its half width and the drawing buffer size in device pixels", () => {
        const m = mount([X1], [Y1], { strokeWidth: 4 });
        m.recorder.resize(PROPS.region, 2);
        lineTest.frame(m.line, PROPS);
        // Three eighths of 4 CSS pixels at DPR 2, plus five eighths of a device pixel.
        expect(uniform(m, "u_half_width")).toEqual([{ name: "u_half_width" }, 1.8125]);
        expect(Array.from(uniform(m, "u_viewport")?.[1] as number[])).toEqual([
          1600, 1200,
        ]);
      });

      it("should draw a line no thinner than one device pixel", () => {
        const m = mount([X1], [Y1], { strokeWidth: 1 });
        m.recorder.resize(PROPS.region, 0.5);
        lineTest.frame(m.line, PROPS);
        expect(uniform(m, "u_half_width")).toEqual([{ name: "u_half_width" }, 0.5]);
      });

      // Blending stops the GPU from skipping the pixels that a later draw covers.
      it("should draw with no blending", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        const from = m.calls.length;
        lineTest.frame(m.line, PROPS);
        const blend = m.calls
          .slice(from)
          .filter(
            (c) => c.op.startsWith("blend") || c.args[0] === canvasTest.GL_ENUMS.BLEND,
          );
        expect(blend).toEqual([]);
      });

      it("should read no attribute location and keep one vertex array per program", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        const from = m.calls.length;
        for (let i = 0; i < 3; i++) lineTest.frame(m.line, PROPS);
        const after = m.calls.slice(from);
        expect(m.calls.filter((c) => c.op === "getAttribLocation")).toEqual([]);
        expect(m.calls.filter((c) => c.op === "createVertexArray")).toHaveLength(2);
        // Each render binds a vertex array for its pass and for its bridges, and
        // unbinds it after each.
        const bound = after
          .filter((c) => c.op === "bindVertexArray")
          .map((c) => c.args[0] != null);
        expect(bound).toEqual(Array.from({ length: 6 }, () => [true, false]).flat());
      });

      it("should never read past the samples of a buffer", () => {
        const N = 8000;
        const RANGE = { start: 0, end: 100 };
        const ramp = Array.from({ length: N }, (_, i) => i);
        const y = ramp.map((i) => (i % 997 === 3 ? NaN : Math.sin(i / 10)));
        const m = mount([series(ramp, 0n, RANGE)], [series(y, 0n, RANGE)]);
        m.xSource.stamps = true;
        const showing = (lower: number, upper: number): line.LineProps => ({
          ...PROPS,
          dataToDecimalScale: new scale.XY(
            scale.Transform.scale<number>(lower, upper).scale(0, 1),
          ),
        });
        for (const [lower, upper] of [
          [0, N - 1],
          [0, 100],
          [4000, 4100],
          [N - 50, N + 50],
        ])
          lineTest.frame(m.line, showing(lower, upper));
        const size = (type: number): number =>
          type === canvasTest.GL_ENUMS.FLOAT ? 4 : 1;
        const draws = m.draws();
        expect(draws.length).toBeGreaterThan(4);
        for (const { args, pointers, sizes } of draws)
          for (const loc of Object.values(LOC)) {
            const p = pointers.get(loc);
            if (p == null) throw new Error(`a draw read no location ${loc}`);
            const last = p.offset + (Number(args[3]) - 1) * p.stride + size(p.type);
            expect(last).toBeLessThanOrEqual(sizes.get(p.buffer) ?? 0);
          }
      });

      describe("two clocks", () => {
        const RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(100));
        const onClock = (data: number[], clock: number): Series =>
          new Series({
            data: new Float32Array(data),
            dataType: DataType.FLOAT32,
            timeRange: RANGE,
            clock,
          });
        const stamps = (seconds: number[], clock: number): MultiSeries =>
          new MultiSeries([
            new Series({
              data: new BigInt64Array(
                seconds.map((s) => TimeStamp.seconds(s).valueOf()),
              ),
              dataType: DataType.TIMESTAMP,
              timeRange: RANGE,
              clock,
            }),
          ]);
        // Draws x on clock 1 against y on clock 2, and returns the runs drawn.
        const drawn = (
          x: number[],
          xSeconds: number[],
          y: number[],
          ySeconds: number[],
        ) => {
          const m = mount([onClock(x, 1)], [onClock(y, 2)]);
          m.xSource.time = stamps(xSeconds, 1);
          m.ySource.time = stamps(ySeconds, 2);
          lineTest.frame(m.line, PROPS);
          return m.runs();
        };

        it("should draw one point per y sample with the x held at its stamp", () => {
          expect(
            drawn([10, 20, 30], [1, 2, 3], [1, 2, 3, 4], [1, 1.5, 2, 2.5]),
          ).toEqual([[0, 4]]);
        });

        it("should join the y samples after the last x stamp to the line", () => {
          const m = mount([onClock([10, 20], 1)], [onClock([1, 2, 3, 4], 2)]);
          m.xSource.time = stamps([1, 2], 1);
          m.ySource.time = stamps([1, 1.5, 2, 2.5], 2);
          lineTest.frame(m.line, PROPS);
          expect(m.runs()).toEqual([[0, 3]]);
          expect(m.bridges()).toEqual([1]);
        });

        it("should draw y across a pause of x", () => {
          expect(
            drawn(
              [1, 2, 3, 80, 90],
              [1, 2, 3, 8, 9],
              [0, 0, 0, 0, 0],
              [3, 5, 6.5, 8, 9],
            ),
          ).toEqual([[0, 5]]);
        });

        it("should draw nothing while the time of x is unknown", () => {
          const m = mount([onClock([10, 20], 1)], [onClock([1, 2], 2)]);
          m.ySource.time = stamps([1, 2], 2);
          lineTest.frame(m.line, PROPS);
          expect(m.runs()).toEqual([]);
        });

        describe("an XY line", () => {
          // x holds 10, 20, and 30 at 1, 2, and 3 s, and y's samples come half a second
          // after each.
          const mountXY = () => {
            const m = mount([onClock([10, 20, 30], 1)], [onClock([1, 2, 3], 2)]);
            m.xSource.time = stamps([1, 2, 3], 1);
            m.ySource.time = stamps([1.5, 2.5, 3.5], 2);
            return m;
          };

          it("should find the y sample under the target by its held x", () => {
            expect(mountXY().line.findByXValue(PROPS, 20).value).toEqual({
              x: 20,
              y: 2,
            });
          });

          it("should bound the y samples whose held x is in the window", () => {
            expect(mountXY().line.yBounds({ lower: 15, upper: 25 }).bounds).toEqual({
              lower: 2,
              upper: 2,
            });
          });

          it("should share one held x across the calls of a frame", () => {
            const m = mountXY();
            const x = vi.spyOn(pair.Hold.prototype, "x");
            onTestFinished(() => x.mockRestore());
            const alloc = vi.spyOn(Series, "alloc");
            onTestFinished(() => alloc.mockRestore());
            lineTest.frame(m.line, PROPS);
            const built = alloc.mock.calls.length;
            m.line.xBounds();
            m.line.yBounds({ lower: 0, upper: 100 });
            m.line.findByXValue(PROPS, 20);
            const [drawn, widened, bounded, found] = x.mock.results.map((r) => r.value);
            expect(widened).toBe(drawn);
            expect(bounded).toBe(drawn);
            expect(found).toBe(drawn);
            expect(alloc).toHaveBeenCalledTimes(built);
          });

          // x's look-back holds 7, 8, and 9 before x's first sample at 2 s, and y's
          // first two samples come before it.
          const mountBack = (backSeconds: number[]) => {
            const m = mount([onClock([10, 20, 30], 1)], [onClock([1, 2, 3, 4], 2)]);
            m.xSource.time = stamps([2, 3, 4], 1);
            m.ySource.time = stamps([1.2, 1.7, 2.5, 3.5], 2);
            m.xSource.lookBack = {
              data: new MultiSeries([onClock([7, 8, 9], 1)]),
              time: stamps(backSeconds, 1),
              end: TimeStamp.seconds(2),
            };
            return m;
          };

          // Returns the runs of a render.
          const rendered = (m: ReturnType<typeof mount>) => {
            const before = m.runs().length;
            lineTest.frame(m.line, PROPS);
            return m.runs().slice(before);
          };

          it("should hold x's look-back for the y samples before x's first sample", () => {
            const m = mountBack([0, 0.5, 1]);
            expect(rendered(m)).toEqual([[2, 2]]);
            expect(rendered(m)).toEqual([[0, 4]]);
            expect(m.line.findByXValue(PROPS, 9).value).toEqual({ x: 9, y: 1 });
          });

          it("should widen x's bounds to the look-back values that y holds", () => {
            const m = mountBack([0, 0.5, 1]);
            lineTest.frame(m.line, PROPS);
            expect(m.line.xBounds().bounds).toEqual({ lower: 9, upper: 30 });
          });

          it("should narrow x's bounds when a new look-back holds no y sample", () => {
            const m = mountBack([0, 0.5, 1]);
            lineTest.frame(m.line, PROPS);
            expect(m.line.xBounds().bounds).toEqual({ lower: 9, upper: 30 });
            m.xSource.lookBack = {
              ...m.xSource.lookBack!,
              end: TimeStamp.seconds(1.1),
            };
            expect(m.line.xBounds().bounds).toEqual({ lower: 10, upper: 30 });
          });

          it("should ask x for its look-back only while it holds x", () => {
            const lookBacks = (m: ReturnType<typeof mount>) => {
              const value = vi.spyOn(m.xSource, "value");
              lineTest.frame(m.line, PROPS);
              lineTest.frame(m.line, PROPS);
              return value.mock.calls.map(([props]) => props?.lookBack);
            };
            const one = mount([onClock([10, 20], 1)], [onClock([1, 2], 1)]);
            one.xSource.time = stamps([1, 2], 1);
            one.ySource.time = stamps([1, 2], 1);
            expect(lookBacks(one)).toEqual([undefined, undefined]);
            expect(lookBacks(mountBack([0, 0.5, 1]))).toEqual([
              undefined,
              pair.LOOK_BACK,
            ]);
          });

          describe("a held x with no point at some y samples", () => {
            // Holds NaN at the two y samples before x's first sample.
            const mountLate = () => {
              const m = mount([onClock([10, 20, 30], 1)], [onClock([1, 2, 3, 4], 2)]);
              m.xSource.time = stamps([2, 3, 4], 1);
              m.ySource.time = stamps([1.2, 1.7, 2.5, 3.5], 2);
              return m;
            };

            // The look-back ends at 7 s and x starts at 20 s, as after a pan, so the y
            // sample at 10 s holds NaN. The NaN sits inside one op.
            const mountGap = () => {
              const m = mount(
                [onClock([70, 10], 1)],
                [onClock([1, 2, 3, 4, 5, 6, 100, 8], 2)],
              );
              m.xSource.time = stamps([20, 21], 1);
              m.ySource.time = stamps([1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 10, 20.5], 2);
              m.xSource.lookBack = {
                data: new MultiSeries([onClock([10, 20, 30, 40, 50, 60], 1)]),
                time: stamps([1, 2, 3, 4, 5, 6], 1),
                end: TimeStamp.seconds(7),
              };
              lineTest.frame(m.line, PROPS);
              return m;
            };

            it("should find the first point of x after the y samples before it", () => {
              const m = mountLate();
              expect(m.line.findByXValue(PROPS, 10).value).toEqual({ x: 10, y: 3 });
            });

            it("should find the first point of x after a gap", () => {
              const m = mountGap();
              expect(m.line.findByXValue(PROPS, 65).value).toEqual({ x: 70, y: 8 });
            });

            it("should take the last point of x for a target past every sample", () => {
              // The y sample at 30 s holds x's last sample, which is NaN.
              const m = mount(
                [onClock([10, 20, 30, 40, NaN], 1)],
                [onClock([1, 2, 3, 4, 5], 2)],
              );
              m.xSource.time = stamps([1, 2, 3, 4, 20], 1);
              m.ySource.time = stamps([1.5, 2.5, 3.5, 4.5, 30], 2);
              expect(m.line.findByXValue(PROPS, 40.01).value).toEqual({ x: 40, y: 4 });
            });

            it("should find the drawn point nearest a target across a gap", () => {
              const m = mountGap();
              lineTest.frame(m.line, PROPS);
              expect(m.line.findDrawnByXValue(PROPS, 68).value).toEqual({
                x: 70,
                y: 8,
              });
              expect(m.line.findDrawnByXValue(PROPS, 62).value).toEqual({
                x: 60,
                y: 6,
              });
            });

            it("should bound only the y samples whose held x is in the window", () => {
              expect(mountLate().line.yBounds({ lower: 5, upper: 25 }).bounds).toEqual({
                lower: 3,
                upper: 4,
              });
              expect(mountGap().line.yBounds({ lower: 0, upper: 100 }).bounds).toEqual({
                lower: 1,
                upper: 8,
              });
            });
          });

          it("should delete the buffers of its held series when removed", () => {
            const m = mountXY();
            lineTest.frame(m.line, PROPS);
            const deletes = () => m.calls.filter((c) => c.op === "deleteBuffer").length;
            expect(deletes()).toBe(0);
            m.remove();
            expect(deletes()).toBe(2);
          });
        });

        describe("an x that is a time", () => {
          const SECONDS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
          const ns = (seconds: number): number =>
            Number(TimeStamp.seconds(seconds).valueOf());
          const showing = (lower: number, upper: number): line.LineProps => ({
            ...PROPS,
            dataToDecimalScale: new scale.XY(
              scale.Transform.scale<number>(ns(lower), ns(upper)).scale(0, 1),
            ),
          });
          // Mounts x as the index of clock 1, and y on clock 2 at SECONDS.
          const mountTime = (xSeconds: number[]) => {
            const x = stamps(xSeconds, 1);
            const m = mount(x.series, [
              onClock(
                SECONDS.map((s) => s * 10),
                2,
              ),
            ]);
            m.xSource.stamps = true;
            m.xSource.time = x;
            m.ySource.time = stamps(SECONDS, 2);
            return m;
          };

          it("should release the series it held for x when x becomes a time", () => {
            const m = mount([onClock([10, 20, 30], 1)], [onClock([1, 2, 3], 2)]);
            m.xSource.time = stamps([1, 2, 3], 1);
            m.ySource.time = stamps([1.5, 2.5, 3.5], 2);
            const x = vi.spyOn(pair.Hold.prototype, "x");
            onTestFinished(() => x.mockRestore());
            lineTest.frame(m.line, PROPS);
            const built = (x.mock.results[0].value as MultiSeries).series;
            expect(built.map((s) => s.refCount)).toEqual([1, 1]);
            m.xSource.stamps = true;
            lineTest.frame(m.line, PROPS);
            expect(built.map((s) => s.refCount)).toEqual([0, 0]);
          });

          it("should draw y at its own stamps before the first stamp of x", () => {
            const m = mountTime([6, 7, 8, 9, 10]);
            lineTest.frame(m.line, showing(0, 11));
            expect(m.runs()).toEqual([[0, 10]]);
          });

          it("should draw y across a pause of x", () => {
            const m = mountTime([1, 2, 3, 8, 9, 10]);
            lineTest.frame(m.line, showing(0, 11));
            expect(m.runs()).toEqual([[0, 10]]);
          });

          it("should find the y sample at its own stamp", () => {
            const m = mountTime([6, 7, 8, 9, 10]);
            expect(m.line.findByXValue(showing(0, 11), ns(2)).value).toEqual({
              x: ns(2),
              y: 20,
            });
          });

          it("should bound the y samples whose stamps are in the window", () => {
            const m = mountTime([6, 7, 8, 9, 10]);
            expect(m.line.yBounds({ lower: ns(1.5), upper: ns(3.5) }).bounds).toEqual({
              lower: 20,
              upper: 30,
            });
          });

          it("should leave the buffer of y's time to the source that holds it", () => {
            const m = mountTime([6, 7, 8, 9, 10]);
            const time = m.ySource.time!.series[0];
            time.acquire();
            lineTest.frame(m.line, showing(0, 11));
            m.remove();
            const deletes = () => m.calls.filter((c) => c.op === "deleteBuffer");
            expect(deletes()).toHaveLength(0);
            time.release();
            expect(deletes()).toHaveLength(1);
          });
        });
      });

      describe("non-finite samples", () => {
        const RANGE = { start: 0, end: 100 };
        const mountRuns = (x: number[], y: number[], yAlignment = 0n) => {
          const m = mount([series(x, 0n, RANGE)], [series(y, yAlignment, RANGE)]);
          lineTest.frame(m.line, PROPS);
          return m;
        };
        const runs = (x: number[], y: number[], yAlignment = 0n) =>
          mountRuns(x, y, yAlignment).runs();

        it("should leave a gap at a NaN y sample", () => {
          expect(runs([0, 1, 2, 3, 4], [10, 20, NaN, 40, 50])).toEqual([
            [0, 2],
            [3, 2],
          ]);
        });

        it("should leave a gap at an infinite x or y sample", () => {
          expect(
            runs([0, 1, 2, 3, Infinity, 5, 6], [1, 2, -Infinity, 4, 5, 6, 7]),
          ).toEqual([
            [0, 2],
            [5, 2],
          ]);
        });

        it("should draw nothing for a finite sample between two NaN samples", () => {
          expect(mountRuns([0, 1, 2, 3], [NaN, 1, NaN, 2]).draws()).toEqual([]);
        });

        it("should draw nothing when every sample is NaN", () => {
          expect(mountRuns([0, 1, 2], [NaN, NaN, NaN]).draws()).toEqual([]);
        });

        it("should find a non-finite x sample through the x offset", () => {
          // x starts one sample before y, so the run begins at x[1].
          expect(runs([0, 1, 2, 3, Infinity, 5], [10, 11, 12, 13, 14], 1n)).toEqual([
            [1, 3],
          ]);
        });
      });

      it("should build its vertex arrays and upload its series again after a restore", () => {
        const RANGE = { start: 0, end: 100 };
        const m = mount([series([0, 1, 2], 0n, RANGE)], [series([1, 2, 3], 0n, RANGE)]);
        const uploads = (from: number): string[] =>
          m.calls
            .slice(from)
            .map((c) => c.op)
            .filter((op) => op === "createBuffer" || op === "bufferData");
        lineTest.frame(m.line, PROPS);
        const restored = m.calls.length;
        m.recorder.restore();
        lineTest.frame(m.line, PROPS);
        // The corners of each program's quad, then the x and y series.
        expect(uploads(restored)).toEqual([
          "createBuffer",
          "bufferData",
          "createBuffer",
          "bufferData",
          "createBuffer",
          "bufferData",
          "createBuffer",
          "bufferData",
        ]);
        const arrays = m.calls
          .slice(restored)
          .filter((c) => c.op === "createVertexArray");
        expect(arrays).toHaveLength(2);
      });

      it("should not join two domains across an infinite sample", () => {
        const y1 = series([10, 20, Infinity], 0n, { start: 0, end: 100 });
        const m = mount([X1, X2], [y1, Y2]);
        lineTest.frame(m.line, PROPS);
        expect(m.runs()).toEqual([
          [0, 2],
          [0, 2],
        ]);
        expect(m.bridges()).toEqual([]);
      });
    });

    describe("reduction", () => {
      const N = 8000;
      const RANGE = { start: 0, end: 100 };
      const wave = (i: number): number => Math.sin(i / 10);
      const ramp = (length: number, alignment = 0n): Series =>
        series(
          Array.from({ length }, (_, i) => i),
          alignment,
          RANGE,
        );
      const waves = (length: number, alignment = 0n): Series =>
        series(
          Array.from({ length }, (_, i) => wave(i)),
          alignment,
          RANGE,
        );
      // The region shows x from lower to upper across 800 pixels.
      const showing = (lower: number, upper: number): line.LineProps => ({
        ...PROPS,
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(lower, upper).scale(0, 1),
        ),
      });
      // Series upload as static draws or sub data, the corners of each program's quad
      // as a static draw when the program compiles, and bridges as dynamic draws. A
      // growing series first sizes its buffer with a static draw.
      const uploads = (m: ReturnType<typeof mount>): number[][] =>
        m.calls
          .flatMap((c) => {
            if (c.op === "bufferSubData") return [c.args[2]];
            const sized = typeof c.args[1] === "number";
            const isStatic = c.args[2] === canvasTest.GL_ENUMS.STATIC_DRAW;
            return c.op === "bufferData" && isStatic && !sized ? [c.args[1]] : [];
          })
          .map((data) => Array.from(data as Float32Array));
      const deletes = (m: ReturnType<typeof mount>): number =>
        m.calls.filter((c) => c.op === "deleteBuffer").length;

      it("should draw a dense window at the group size of its pixel density", () => {
        const m = mount([ramp(N)], [waves(N)]);
        lineTest.frame(m.line, showing(0, N - 1));
        // 10 samples per pixel at 2 pixels per group rounds down to groups of 16.
        expect(m.runs()).toEqual([[0, 2 * (N / 16)]]);
        expect(uploads(m).every((u) => u.length < N)).toBe(true);
      });

      it("should draw full resolution when a group holds under two samples", () => {
        const m = mount([ramp(N)], [waves(N)]);
        lineTest.frame(m.line, showing(0, N - 1));
        lineTest.frame(m.line, showing(0, 100));
        expect(m.runs().at(-1)).toEqual([0, N]);
        expect(deletes(m)).toBe(2);
      });

      it("should draw ops of reduced series unchanged, and reduce the rest at their group size", () => {
        const reduced = (data: number[]) =>
          new Series({
            data: new Float32Array(data),
            dataType: DataType.FLOAT32,
            alignment: 0n,
            alignmentMultiple: 2n,
            timeRange: new TimeRange(0, 50),
          });
        const tiles = Array.from({ length: N / 2 }, (_, i) => -2 * i);
        const raw = (s: Series) =>
          new Series({
            data: s.data,
            dataType: DataType.FLOAT32,
            alignment: 1n << 32n,
            timeRange: new TimeRange(50, 100),
          });
        const m = mount(
          [reduced(tiles), raw(ramp(N))],
          [reduced(tiles), raw(waves(N))],
        );
        lineTest.frame(m.line, showing(-N, N - 1));
        expect(m.runs()).toEqual([
          [0, N / 2],
          [0, 2 * (N / 4)],
        ]);
      });

      it("should upload only the groups that a growing buffer adds", () => {
        const createGrowing = () =>
          Series.alloc({
            capacity: N,
            dataType: DataType.FLOAT32,
            timeRange: new TimeRange(0, 100),
          });
        const write = (s: Series, values: number[]) =>
          s.write(new Series(new Float32Array(values)));
        const x = createGrowing();
        const y = createGrowing();
        const indexes = (from: number, to: number) =>
          Array.from({ length: to - from }, (_, i) => from + i);
        write(x, indexes(0, N / 2));
        write(y, indexes(0, N / 2).map(wave));
        const m = mount([x], [y]);
        lineTest.frame(m.line, showing(0, N - 1));
        expect(m.runs()).toEqual([[0, N / 16]]);
        const before = uploads(m).length;
        const ran = m.runs().length;
        const bridged = m.bridges().length;
        // A complete group reduced again would upload the change.
        (y.data as Float32Array)[0] = 1000;
        write(x, indexes(N / 2, N / 2 + 10));
        const tail = indexes(N / 2, N / 2 + 9).map(wave);
        write(y, [...tail, -5]);
        lineTest.frame(m.line, showing(0, N - 1));
        // The tail draws its two segments with the bridges, from no buffer of its own.
        expect(m.runs().slice(ran)).toEqual([[0, N / 16]]);
        expect(m.bridges().slice(bridged)).toEqual([2]);
        expect(uploads(m).slice(before)).toEqual([]);
        // The tail starts at the last complete point.
        const top = N / 2 + tail.indexOf(Math.max(...tail));
        const segments = m.calls.findLast(
          (c) =>
            c.op === "bufferData" && c.args[2] === canvasTest.GL_ENUMS.DYNAMIC_DRAW,
        );
        const [x0, , x1, y1, , , x2, y2] = Array.from(
          segments?.args[1] as Float32Array,
          // x shows from 0 to N - 1 in decimal space.
          (v, i) => (i % 2 === 0 ? v * (N - 1) : v),
        );
        expect(x0).toBeCloseTo(Math.max(...uploads(m)[before - 2]), 1);
        expect(x1).toBeCloseTo(top, 1);
        expect(x2).toBeCloseTo(N / 2 + 9, 1);
        expect([y1, y2]).toEqual([Math.fround(Math.max(...tail)), -5]);
        // A tail built again for a new sample makes and frees no buffer.
        const called = m.calls.length;
        write(x, [N / 2 + 10]);
        write(y, [wave(N / 2 + 10)]);
        lineTest.frame(m.line, showing(0, N - 1));
        const ops = m.calls.slice(called).map((c) => c.op);
        expect(m.bridges().slice(bridged)).toEqual([2, 2]);
        expect(ops).not.toContain("createBuffer");
        expect(ops).not.toContain("deleteBuffer");
        expect(uploads(m).slice(before)).toEqual([]);
        write(x, indexes(N / 2 + 11, N / 2 + 16));
        write(y, indexes(N / 2 + 11, N / 2 + 16).map(wave));
        const grown = uploads(m).length;
        lineTest.frame(m.line, showing(0, N - 1));
        expect(
          uploads(m)
            .slice(grown)
            .map((u) => u.length),
        ).toEqual([2, 2]);
        // The group that completes replaces a tail that owns no buffer to free.
        expect(deletes(m)).toBe(0);
      });

      it("should release its reduced series when deleted", () => {
        const m = mount([ramp(N)], [waves(N)]);
        lineTest.frame(m.line, showing(0, N - 1));
        expect(deletes(m)).toBe(0);
        m.remove();
        expect(deletes(m)).toBe(2);
      });

      it("should reduce by its y source's aggregation and groups per column", () => {
        const decimated = mount([ramp(N)], [waves(N)]);
        decimated.ySource.aggregation = "decimate";
        lineTest.frame(decimated.line, showing(0, N - 1));
        expect(decimated.runs()).toEqual([[0, N / 16]]);
        const fine = mount([ramp(N)], [waves(N)], { groupsPerColumn: 1 });
        lineTest.frame(fine.line, showing(0, N - 1));
        expect(fine.runs()).toEqual([[0, 2 * (N / 8)]]);
      });

      it("should round down the averages of integer series", () => {
        const timeRange = new TimeRange(RANGE.start, RANGE.end);
        const x = new Series({
          data: new BigInt64Array(Array.from({ length: N }, (_, i) => BigInt(i))),
          dataType: DataType.TIMESTAMP,
          timeRange,
        });
        const bits = new Series({
          data: new Int16Array(Array.from({ length: N }, (_, i) => i % 2)),
          timeRange,
        });
        const m = mount([x], [bits]);
        m.ySource.aggregation = "average";
        lineTest.frame(m.line, showing(0, N - 1));
        const [xs, ys] = uploads(m).slice(-2);
        expect(xs.slice(0, 2)).toEqual([7, 23]);
        expect(new Set(ys)).toEqual(new Set([0]));
      });
    });

    describe("view", () => {
      const N = 100_000;
      const RANGE = { start: 0, end: 100 };
      const ramp = () =>
        series(
          Array.from({ length: N }, (_, i) => i),
          0n,
          RANGE,
        );
      const showing = (lower: number, upper: number): line.LineProps => ({
        ...PROPS,
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(lower, upper).scale(0, 1),
        ),
      });
      const mountStamps = (stamps: boolean) => {
        const m = mount([ramp()], [ramp()]);
        m.xSource.stamps = stamps;
        return m;
      };
      it("should draw only the samples in view of an ascending x", () => {
        const m = mountStamps(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        expect(m.runs()).toEqual([[49_152, 1024]]);
      });

      it("should draw more samples as the view widens", () => {
        const m = mountStamps(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        lineTest.frame(m.line, showing(50_000, 50_700));
        expect(m.runs().at(-1)?.[1]).toBe(2048);
      });

      it("should move the samples it draws as the view pans", () => {
        const m = mountStamps(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        lineTest.frame(m.line, showing(60_000, 60_100));
        expect(m.runs().at(-1)).toEqual([59_392, 1024]);
      });

      it("should draw every sample of an x not known to ascend", () => {
        const m = mountStamps(false);
        lineTest.frame(m.line, showing(50_000, 50_100));
        expect(m.runs()).toEqual([[0, N]]);
      });
    });

    describe("zero", () => {
      // X1 holds x 0, 1, and 2, so a zero of 1 draws them at -1, 0, and 1.
      const zero = new TimeStamp(1);

      it("should shift its x bounds by its zero", () => {
        const { bounds: plain } = mount([X1], [Y1]).line.xBounds();
        expect(mount([X1], [Y1], { zero }).line.xBounds().bounds).toEqual({
          lower: plain.lower - 1,
          upper: plain.upper - 1,
        });
      });

      it("should read the y bounds of a window measured from its zero", () => {
        const plain = mount([X1], [Y1]).line.yBounds({ lower: 0, upper: 1 });
        const shifted = mount([X1], [Y1], { zero });
        expect(shifted.line.yBounds({ lower: -1, upper: 0 })).toEqual(plain);
      });

      it("should find a sample by its x from its zero", () => {
        const m = mount([X1], [Y1], { zero });
        expect(m.line.findByXValue(PROPS, 0).value).toEqual({ x: 0, y: 20 });
      });

      it("should find a drawn point by its x from its zero", () => {
        const m = mount([X1], [Y1], { zero });
        lineTest.frame(m.line, PROPS);
        expect(m.line.findDrawnByXValue(PROPS, 1).value).toEqual({ x: 1, y: 30 });
      });

      describe("span", () => {
        // The axis values -1 to 1 fill the region, and the span ends at axis value 0.
        const props: line.LineProps = {
          ...PROPS,
          dataToDecimalScale: new scale.XY(
            scale.Transform.scale<number>(-1, 1).scale(0, 1),
          ),
          span: { lower: -Infinity, upper: 0 },
        };

        it("should read and clip its span measured from its zero", () => {
          const m = mount([X1], [Y1], { zero });
          const value = vi.spyOn(m.xSource, "value");
          lineTest.frame(m.line, props);
          expect(value.mock.calls[0][0]?.span).toEqual({ lower: -Infinity, upper: 1 });
          expect(m.recorder.scissorCalls).toEqual([
            {
              region: box.construct({ x: 0, y: 0 }, { x: 400, y: 600 }),
              overScan: xy.ZERO,
              canvases: ["gl"],
            },
          ]);
        });

        it("should find points only inside its span measured from its zero", () => {
          const m = mount([X1], [Y1], { zero });
          lineTest.frame(m.line, props);
          expect(m.line.findByXValue(props, -1).value).toEqual({ x: -1, y: 10 });
          expect(m.line.findByXValue(props, 0.6).value.x).toBeNaN();
          expect(m.line.findDrawnByXValue(props, -0.6).value).toEqual({ x: -1, y: 10 });
          expect(m.line.findDrawnByXValue(props, 0.6).value.x).toBeNaN();
        });
      });
    });

    describe("opacity", () => {
      const lineColor = (opacity: number, hex = "#ff0000"): number[] => {
        const m = mount([X1], [Y1], { opacity, color: color.construct(hex) });
        lineTest.frame(m.line, PROPS);
        const set = m.calls.find((c) => c.op === "uniform4fv");
        if (set == null) throw new Error("the line set no color");
        return [...(set.args[1] as Iterable<number>)];
      };

      it("should draw a faded line in an opaque color unlike its own", () => {
        const faded = lineColor(0.25);
        expect(faded).not.toEqual(lineColor(1));
        expect(faded[3]).toBeCloseTo(1);
      });

      it("should draw a translucent color as an opaque color", () => {
        const translucent = lineColor(1, "#ff000080");
        expect(translucent).not.toEqual(lineColor(1));
        expect(translucent[3]).toBeCloseTo(1);
      });
    });

    describe("findByXValue", () => {
      const X = series(
        Array.from({ length: 30 }, (_, i) => i),
        0n,
        { start: 0, end: 100 },
      );
      const Y = series(
        Array.from({ length: 30 }, (_, i) => i * 10),
        0n,
        { start: 0, end: 100 },
      );

      it("should return the sample under the target", () => {
        const m = mount([X], [Y]);
        expect(m.line.findByXValue(PROPS, 3).value).toEqual({ x: 3, y: 30 });
      });

      it("should return no value past either end of the line's data", () => {
        const m = mount([X], [Y]);
        expect(m.line.findByXValue(PROPS, -1).value.x).toBeNaN();
        expect(m.line.findByXValue(PROPS, 30).value.x).toBeNaN();
      });

      it("should return a sample within 12 pixels of either end of the data", () => {
        // PROPS draws one unit of x across 800 pixels.
        const m = mount([X1], [Y1]);
        expect(m.line.findByXValue(PROPS, -6 / 800).value).toEqual({ x: 0, y: 10 });
        expect(m.line.findByXValue(PROPS, -13 / 800).value.x).toBeNaN();
        expect(m.line.findByXValue(PROPS, 2 + 6 / 800).value).toEqual({ x: 2, y: 30 });
        expect(m.line.findByXValue(PROPS, 2 + 13 / 800).value.x).toBeNaN();
      });

      it("should return the exact value of a float64 sample", () => {
        const y = new Series({
          data: new Float64Array([0.1, 0.2, 0.3]),
          timeRange: new TimeRange(0, 100),
        });
        const m = mount([X1], [y]);
        expect(m.line.findByXValue(PROPS, 1).value).toEqual({ x: 1, y: 0.2 });
      });

      it("should return a NaN sample under the target", () => {
        const y = series([0, NaN, 20], 0n, { start: 0, end: 100 });
        const m = mount([X1], [y]);
        const { value } = m.line.findByXValue(PROPS, 1);
        expect(value.x).toBe(1);
        expect(value.y).toBeNaN();
      });

      it("should return a NaN x when no y sample shares the target's alignment", () => {
        const y = series([0, 10, 20], 5n, { start: 0, end: 100 });
        const m = mount([X1], [y]);
        expect(m.line.findByXValue(PROPS, 1).value.x).toBeNaN();
      });

      it("should return a NaN y for a y series of another alignment multiple", () => {
        const y = new Series({
          data: new Float32Array([10, 20]),
          alignment: 0n,
          alignmentMultiple: 2n,
          timeRange: new TimeRange(0, 100),
        });
        const m = mount([X1], [y]);
        expect(m.line.findByXValue(PROPS, 1).value.y).toBeNaN();
      });
    });

    describe("units", () => {
      const T = { start: 0, end: 100 };
      const inUnit = (units: string, data: number[], alignment = 0n): Series =>
        new Series({
          data: new Float32Array(data),
          alignment,
          timeRange: new TimeRange(T.start, T.end),
          unit: units,
        });
      const C = inUnit("°C", [0, 100, 50]);
      const F = inUnit("°F", [32, 212, 122]);
      const IN_F = { units: { x: "", y: "°F" } };
      const yBounds = (m: ReturnType<typeof mount>) =>
        m.line.yBounds(bounds.INFINITE).bounds;

      it("should give y bounds in the unit of the axis", () => {
        const { lower, upper } = yBounds(mount([X1], [C], IN_F));
        expect(lower).toBeCloseTo(32, 4);
        expect(upper).toBeCloseTo(212, 4);
      });

      it("should give y bounds of the samples in a window in the unit", () => {
        const m = mount([X1], [C], IN_F);
        const { lower, upper } = m.line.yBounds({ lower: 0.9, upper: 1.1 }).bounds;
        expect(upper).toBeCloseTo(212, 4);
        expect(lower).toBeGreaterThanOrEqual(32);
      });

      it("should join the y bounds of samples in two units", () => {
        const later = inUnit("°F", [-40, 32], 3n);
        const x = new Series({
          data: new Float32Array([3, 4]),
          alignment: 3n,
          timeRange: new TimeRange(T.start, T.end),
        });
        const { lower, upper } = yBounds(mount([X1, x], [C, later], IN_F));
        expect(lower).toBeCloseTo(-40, 4);
        expect(upper).toBeCloseTo(212, 4);
      });

      it("should leave samples that cannot convert out of the bounds and the line", () => {
        const psi = inUnit("psi", [9000, 9001], 3n);
        const x = new Series({
          data: new Float32Array([3, 4]),
          alignment: 3n,
          timeRange: new TimeRange(T.start, T.end),
        });
        const m = mount([X1, x], [C, psi], IN_F);
        expect(yBounds(m).upper).toBeCloseTo(212, 4);
        lineTest.frame(m.line, PROPS);
        expect(m.runs()).toEqual([[0, 3]]);
        expect(m.bridges()).toEqual([]);
      });

      it("should draw samples with no unit as they are", () => {
        const m = mount([X1], [Y1], IN_F);
        expect(yBounds(m)).toEqual({ lower: 10, upper: 30 });
        lineTest.frame(m.line, PROPS);
        expect(m.runs()).toEqual([[0, 3]]);
      });

      it("should draw recorded samples through a scale that converts them", () => {
        // The y of a recorded value on screen, by the scale that the line sends.
        const createPosition = (m: ReturnType<typeof mount>) => {
          lineTest.frame(m.line, PROPS);
          const yOf = (name: string): number => {
            const set = m.calls.findLast(
              ({ args }) => (args[0] as { name?: string } | null)?.name === name,
            );
            if (set == null) throw new Error(`the line set no ${name}`);
            return (set.args[1] as number[])[1];
          };
          const [magnitude, offset] = [
            yOf("u_scale_aggregate"),
            yOf("u_offset_aggregate"),
          ];
          return (v: number) => v * magnitude + offset;
        };
        const celsius = createPosition(mount([X1], [C], IN_F));
        const fahrenheit = createPosition(mount([X1], [F], IN_F));
        expect(celsius(0)).toBeCloseTo(fahrenheit(32), 3);
        expect(celsius(100)).toBeCloseTo(fahrenheit(212), 3);
      });

      it("should upload nothing new when the unit of the axis changes", () => {
        const m = mount([X1], [C], IN_F);
        lineTest.frame(m.line, PROPS);
        const from = m.calls.length;
        m.update({ units: { x: "", y: "K" } });
        lineTest.frame(m.line, PROPS);
        const calls = m.calls.slice(from);
        expect(calls.some(isDraw)).toBe(true);
        expect(calls.filter((c) => c.op === "bufferData")).toEqual([]);
      });

      it("should find a value in the unit of the axis, and name it", () => {
        const found = mount([X1], [C], IN_F).line.findByXValue(PROPS, 1);
        expect(found.value.x).toBe(1);
        expect(found.value.y).toBeCloseTo(212, 4);
        expect(found.units).toBe("°F");
      });

      describe("of x", () => {
        const PSI = inUnit("psi", [0, 100, 200]);
        const IN_BAR = { units: { x: "bar", y: "" } };

        it("should give x bounds in the unit of the axis", () => {
          const { lower, upper } = mount([PSI], [Y1], IN_BAR).line.xBounds().bounds;
          expect(lower).toBeCloseTo(0, 5);
          expect(upper).toBeCloseTo(13.789515, 4);
        });

        it("should find a value by its x in the unit of the axis", () => {
          const m = mount([PSI], [Y1], IN_BAR);
          m.line.xBounds();
          const { value } = m.line.findByXValue(PROPS, 6.894757);
          expect(value.x).toBeCloseTo(6.894757, 4);
          expect(value.y).toBe(20);
        });
      });
    });

    describe("findDrawnByXValue", () => {
      const X = series(
        Array.from({ length: 30 }, (_, i) => i),
        0n,
        { start: 0, end: 100 },
      );
      const Y = series(
        Array.from({ length: 30 }, (_, i) => i * 10),
        0n,
        { start: 0, end: 100 },
      );

      // Renders the line across props, then finds the drawn point nearest target.
      const find = (m: ReturnType<typeof mount>, target: number, props = PROPS) => {
        lineTest.frame(m.line, props);
        return m.line.findDrawnByXValue(props, target).value;
      };

      // 4000 samples in [0, 4), then 10 in [100, 1000] that reduce as one group.
      const mountBursty = () => {
        const dense = Array.from({ length: 4000 }, (_, i) => i / 1000);
        const sparse = Array.from({ length: 10 }, (_, i) => (i + 1) * 100);
        const x = series([...dense, ...sparse], 0n, { start: 0, end: 100 });
        const y = series([...dense.map(() => 0), 0, 5, 10, 5, 3, 2, 1, -10, 0, 1], 0n, {
          start: 0,
          end: 100,
        });
        return mount([x], [y]);
      };
      const BURSTY_PROPS: line.LineProps = {
        ...PROPS,
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(0, 1000).scale(0, 1),
        ),
      };

      it("should return no point before the line draws", () => {
        expect(mount([X], [Y]).line.findDrawnByXValue(PROPS, 3).value.x).toBeNaN();
      });

      it("should return the sample nearest the target", () => {
        const m = mount([X], [Y]);
        expect(find(m, 3)).toEqual({ x: 3, y: 30 });
        expect(find(m, 3.4)).toEqual({ x: 3, y: 30 });
        expect(find(m, 3.6)).toEqual({ x: 4, y: 40 });
      });

      it("should return the nearest sample across a gap between domains", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        expect(find(m, 3)).toEqual({ x: 2, y: 30 });
        expect(find(m, 4)).toEqual({ x: 5, y: 40 });
      });

      it("should return no point past either end of the line's data", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        expect(find(m, -1).x).toBeNaN();
        expect(find(m, 10).x).toBeNaN();
      });

      it("should return a point past the data within 12 pixels of the target", () => {
        // PROPS draws one unit of x across 800 pixels.
        const m = mount([X1], [Y1]);
        expect(find(m, 2 + 6 / 800)).toEqual({ x: 2, y: 30 });
        expect(find(m, 2 + 13 / 800).x).toBeNaN();
      });

      it("should skip an x sample that is NaN", () => {
        const x = series([0, 1, NaN], 0n, { start: 0, end: 100 });
        expect(find(mount([x, X2], [Y1, Y2]), 1.9)).toEqual({ x: 1, y: 20 });
      });

      it("should return the drawn point nearest a sample that reduction drops", () => {
        expect(find(mountBursty(), 500, BURSTY_PROPS)).toEqual({ x: 300, y: 10 });
      });

      it("should return the y bounds of every point the line drew", () => {
        const m = mountBursty();
        lineTest.frame(m.line, BURSTY_PROPS);
        const { bounds } = m.line.findDrawnByXValue(BURSTY_PROPS, 2);
        expect(bounds).toEqual({ lower: -10, upper: 10 });
      });

      it("should leave samples the line cut out of view out of the y bounds", () => {
        // A spike of 1000 at sample 4500 lies past the samples that [0, 100] draws.
        const length = 5000;
        const x = series(
          Array.from({ length }, (_, i) => i),
          0n,
          { start: 0, end: 100 },
        );
        const y = series(
          Array.from({ length }, (_, i) => (i === 4500 ? 1000 : i % 2)),
          0n,
          { start: 0, end: 100 },
        );
        const m = mount([x], [y]);
        m.xSource.stamps = true;
        const props: line.LineProps = {
          ...PROPS,
          dataToDecimalScale: new scale.XY(
            scale.Transform.scale<number>(0, 100).scale(0, 1),
          ),
        };
        lineTest.frame(m.line, props);
        const { bounds } = m.line.findDrawnByXValue(props, 50);
        expect(bounds).toEqual({ lower: 0, upper: 1 });
      });
    });
  });

  describe("ChannelData against a Core", () => {
    const synnax = createTestClient();
    const feed = synnax.openFeed();
    const client: telem.Client = {
      feed,
      channels: synnax.channels,
      timesWithData: async (tr, key) => await synnax.timesWithData(tr, key),
      now: () => TimeStamp.now(),
    };
    afterAll(async () => await feed.close());

    // Renders a line of y against x in the window, and scales x from bounds to 0-1.
    const renderXY = (
      xKey: channel.Key,
      yKey: channel.Key,
      window: telem.ChannelDataProps["window"],
      [lower, upper]: [number, number],
    ) => {
      const { gl, calls } = canvasTest.createGL();
      const recorder = canvasTest.record();
      (recorder as { gl: unknown }).gl = gl;
      const props: line.LineProps = {
        region: box.construct(0, 0, 800, 600),
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(lower, upper).scale(0, 1),
        ),
      };
      recorder.resize(props.region, 1);
      const h = renderAether(lineTest.Host, {
        state: {},
        render: recorder,
        telem: { factories: [telem.createFactory(client)] },
        registry: { [line.Line.TYPE]: line.Line },
        children: {
          line: {
            type: line.Line.TYPE,
            state: {
              x: telem.channelData({
                channel: xKey,
                xChannel: xKey,
                window,
              }),
              y: telem.channelData({
                channel: yKey,
                xChannel: xKey,
                window,
              }),
              color: color.construct("#ff0000"),
            },
          },
        },
      });
      return { plotted: h.child<line.Line>("line"), props, calls };
    };

    const COUNT = 10_000;
    const SPIKE = 10;

    // Writes COUNT samples one millisecond apart. Data sample i holds sin(i / 100), or
    // SPIKE at spikeAt.
    const writeChannels = async (spikeAt?: number) => {
      const data = await createChannel();
      const start = TimeStamp.seconds(1_000_000);
      await synnax.write(start, {
        time: Array.from({ length: COUNT }, (_, i) =>
          start.add(TimeSpan.milliseconds(i)),
        ),
        [data]: Array.from({ length: COUNT }, (_, i) =>
          i === spikeAt ? SPIKE : Math.sin(i / 100),
        ),
      });
      const home = new TimeRange(start, start.add(TimeSpan.milliseconds(COUNT)));
      return { data, home };
    };

    const create = (
      props: Partial<telem.ChannelDataProps>,
      from: telem.Client = client,
    ) => new telem.ChannelData(from, props);

    const createWindowed = (
      dataKey: channel.Key,
      window: Window,
      from: telem.Client = client,
    ) => ({
      x: create({ channel: dataKey, time: true, window }, from),
      y: create({ channel: dataKey, window }, from),
    });

    const createPair = (
      dataKey: channel.Key,
      home: TimeRange,
      from: telem.Client = client,
    ) => createWindowed(dataKey, staticWindow(home), from);

    // Resolves when done holds, checking it at each change of the sources. Core reads
    // set the wait, so the test timeout bounds it, not a poll timeout.
    const until = async (
      sources: telem.ChannelData[],
      done: () => boolean,
    ): Promise<void> => {
      const { promise, resolve } = Promise.withResolvers<void>();
      const check = () => {
        if (done()) resolve();
      };
      const stops = sources.map((s) => s.onChange(check));
      check();
      await promise;
      stops.forEach((stop) => stop());
    };

    const settle = async (...sources: telem.ChannelData[]): Promise<void> =>
      await until(sources, () =>
        sources.every((s) => s.value().status.variant !== "loading"),
      );

    const drawn = (x: MultiSeries, y: MultiSeries, stretches?: bigint[]) =>
      line.buildDrawOperations(x, y, line.DEFAULT_OVERLAP_THRESHOLD, stretches);

    // Returns the separate lines the sources draw: their ops less the joins between
    // them.
    const linesOf = (x: telem.ChannelData, y: telem.ChannelData): number => {
      const { data, stretches } = y.value();
      const ops = drawn(x.value().data[1], data[1], stretches);
      return ops.length - line.bridgeVertices(ops, scale.XY.IDENTITY).length / 4;
    };

    // Writes count samples spaced by step from start in one writer session.
    const writeRun = async (
      key: channel.Key,
      start: TimeStamp,
      count: number,
      step: TimeSpan,
    ): Promise<void> => {
      const writer = await synnax.openWriter({
        start,
        channels: key,
      });
      const BATCH = 100;
      for (let i = 0; i < count; i += BATCH) {
        const n = Math.min(BATCH, count - i);
        await writer.write({
          time: Array.from({ length: n }, (_, k) => start.add(step.mult(i + k))),
          [key]: new Float32Array(n).fill(i),
        });
      }
      await writer.close();
    };

    const createChannel = async (): Promise<channel.Key> =>
      (await newStoredChannel(synnax, DataType.FLOAT32)).key;

    it("should draw one point per y sample of an XY line on two clocks", async () => {
      const xKey = await createChannel();
      const yKey = await createChannel();
      const start = TimeStamp.seconds(2_000_000);
      const at = (n: number, step: TimeSpan) =>
        Array.from({ length: n }, (_, i) => start.add(step.mult(i)));
      await synnax.write(start, {
        time: at(10, TimeSpan.seconds(1)),
        [xKey]: Array.from({ length: 10 }, (_, i) => i),
      });
      await synnax.write(start, {
        time: at(20, TimeSpan.milliseconds(500)),
        [yKey]: Array.from({ length: 20 }, (_, i) => i),
      });
      const window = staticWindow(
        new TimeRange(start, start.add(TimeSpan.seconds(10))),
      );
      const { plotted, props, calls } = renderXY(xKey, yKey, window, [0, 10]);
      // The y samples up to x's last stamp draw in runs, and a bridge joins the last.
      await vi.waitFor(
        () => {
          calls.length = 0;
          lineTest.frame(plotted, props);
          const runs = drawsOf(calls).filter((d) => !isBridge(d));
          expect(math.sum(runs.map(({ args }) => Number(args[3]) + 1))).toBe(19);
        },
        { timeout: 10_000 },
      );
      // y samples every 0.5 s hold the x sample of each whole second.
      expect(
        Array.from({ length: 10 }, (_, k) => plotted.findByXValue(props, k).value),
      ).toEqual(Array.from({ length: 10 }, (_, k) => ({ x: k, y: 2 * k })));
    });

    it("should hold x's sample from before the window at the left edge", async () => {
      const xKey = await createChannel();
      const yKey = await createChannel();
      const start = TimeStamp.seconds(3_000_000);
      // x holds i at 1 Hz from 20 s before start, so its sample at start holds 20.
      const xStart = start.sub(TimeSpan.seconds(20));
      await synnax.write(xStart, {
        time: Array.from({ length: 30 }, (_, i) => xStart.add(TimeSpan.seconds(i))),
        [xKey]: Array.from({ length: 30 }, (_, i) => i),
      });
      // y holds j every 100 ms from half a second after start.
      const yStart = start.add(TimeSpan.milliseconds(500));
      await synnax.write(yStart, {
        time: Array.from({ length: 95 }, (_, j) =>
          yStart.add(TimeSpan.milliseconds(100 * j)),
        ),
        [yKey]: Array.from({ length: 95 }, (_, j) => j),
      });
      const window = staticWindow(
        new TimeRange(yStart, start.add(TimeSpan.seconds(10))),
      );
      const { plotted, props } = renderXY(xKey, yKey, window, [20, 30]);
      // The five y samples before x's first sample in the window hold x's sample at
      // start.
      await vi.waitFor(
        () => {
          lineTest.frame(plotted, props);
          expect(plotted.findByXValue(props, 20).value).toEqual({ x: 20, y: 0 });
        },
        { timeout: 10_000 },
      );
      expect(plotted.findByXValue(props, 21).value).toEqual({ x: 21, y: 5 });
    });

    it("should pair every reduced x sample with a y sample", async () => {
      const { data, home } = await writeChannels();
      const { x, y } = createPair(data, home);
      await settle(x, y);
      const [xBounds, xs] = x.value().data;
      const [, ys] = y.value().data;
      expect(xBounds).toEqual(home.numericBounds);
      expect(xs.length).toBe(ys.length);
      expect(xs.length).toBeLessThan(COUNT);
      expect(xs.series.map((s) => s.alignment)).toEqual(
        ys.series.map((s) => s.alignment),
      );
      expect(ys.series.every((s) => s.alignmentMultiple > 1n)).toBe(true);
      const ops = drawn(xs, ys);
      expect(math.sum(ops.map((op) => op.count))).toBe(ys.length);
      expect(y.value().data[0].upper).toBeCloseTo(1, 3);
      expect(y.value().data[0].lower).toBeCloseTo(-1, 3);
      x.cleanup();
      y.cleanup();
    });

    it("should keep a spike that an average drops inside the line's bounds", async () => {
      const { data, home } = await writeChannels(COUNT / 2);
      const y = create({
        channel: data,
        window: staticWindow(home),
        aggregation: "average",
      });
      await settle(y);
      expect(y.value().data[0].upper).toBeLessThan(SPIKE / 2);
      await until([y], () => y.value({ extremesKept: true }).data[0].upper === SPIKE);
      y.cleanup();
    });

    it("should draw finer tiles for a zoomed view", async () => {
      const { data, home } = await writeChannels();
      const { x, y } = createPair(data, home);
      await settle(x, y);
      const homePoints = y.value().data[1].length;
      const start = Number(home.start.valueOf());
      const v: telem.ValueProps = {
        bounds: {
          lower: start,
          upper: start + Number(TimeSpan.milliseconds(500).valueOf()),
        },
        points: 1000,
      };
      x.value(v);
      y.value(v);
      await until([x, y], () => {
        const [xr, yr] = [x.value(v), y.value(v)];
        return (
          xr.status.variant !== "loading" &&
          yr.status.variant !== "loading" &&
          yr.data[1].length > 0
        );
      });
      const xs = x.value(v).data[1];
      const ys = y.value(v).data[1];
      expect(ys.series.every((s) => s.alignmentMultiple === 1n)).toBe(true);
      expect(ys.length).toBeGreaterThanOrEqual(500);
      expect(ys.length).toBeLessThan(homePoints + 1024);
      expect(math.sum(drawn(xs, ys).map((op) => op.count))).toBe(ys.length);
      x.cleanup();
      y.cleanup();
    });

    it("should break a line where a writer restarted, live and read back", async () => {
      const key = await createChannel();
      const count = 200;
      // Samples sparser than the read back's detail, so no tile of it reduces them.
      const step = TimeSpan.milliseconds(4);
      const start = TimeStamp.now().sub(TimeSpan.seconds(10));
      const live = createWindowed(key, dynamicWindow(TimeSpan.seconds(60)));
      await settle(live.x, live.y);
      await writeRun(key, start, count, step);
      await writeRun(key, start.add(TimeSpan.seconds(1)), count, step);
      await until([live.y], () => live.y.value().data[1].length === 2 * count);
      expect(linesOf(live.x, live.y)).toBe(2);
      live.x.cleanup();
      live.y.cleanup();
      const end = start.add(TimeSpan.seconds(2));
      const reloaded = synnax.openFeed();
      const read = createPair(key, new TimeRange(start, end), {
        ...client,
        feed: reloaded,
      });
      await settle(read.x, read.y);
      await until([read.y], () => read.y.value().data[1].length === 2 * count);
      expect(linesOf(read.x, read.y)).toBe(2);
      read.x.cleanup();
      read.y.cleanup();
      await reloaded.close();
    });

    it("should draw one line where a writer pauses across a raw block", async () => {
      const key = await createChannel();
      const count = 100;
      const step = TimeSpan.milliseconds(10);
      const start = TimeStamp.now();
      // The pause is longer than a raw block, so the samples after it start another.
      const resumed = start.add(TimeSpan.seconds(70));
      const live = createWindowed(key, dynamicWindow(TimeSpan.seconds(100)));
      await settle(live.x, live.y);
      const writer = await synnax.openWriter({
        start,
        channels: key,
      });
      for (const from of [start, resumed])
        await writer.write({
          time: Array.from({ length: count }, (_, k) => from.add(step.mult(k))),
          [key]: new Float32Array(count).fill(1),
        });
      await writer.close();
      // The stream can send both writes as one series, which the join holds whole
      // until its catch-up read lands. Then each raw block holds its own series.
      await until([live.y], () => {
        const ys = live.y.value().data[1];
        return ys.length === 2 * count && ys.series.length > 1;
      });
      expect(linesOf(live.x, live.y)).toBe(1);
      live.x.cleanup();
      live.y.cleanup();
      const reloaded = synnax.openFeed();
      const read = createPair(
        key,
        new TimeRange(start, resumed.add(TimeSpan.seconds(1))),
        { ...client, feed: reloaded },
      );
      await settle(read.x, read.y);
      await until([read.y], () => read.y.value().data[1].length === 2 * count);
      expect(linesOf(read.x, read.y)).toBe(1);
      read.x.cleanup();
      read.y.cleanup();
      await reloaded.close();
    });

    it("should draw one line while a writer's samples cross raw blocks", async () => {
      const key = await createChannel();
      const count = 7_000;
      const live = createWindowed(key, dynamicWindow(TimeSpan.seconds(100)));
      await settle(live.x, live.y);
      await writeRun(key, TimeStamp.now(), count, TimeSpan.milliseconds(10));
      // A held series stays whole until its catch-up read lands.
      await until([live.y], () => {
        const ys = live.y.value().data[1];
        return ys.length === count && ys.series.length > 1;
      });
      expect(linesOf(live.x, live.y)).toBe(1);
      live.x.cleanup();
      live.y.cleanup();
    });
  });
});
