// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import {
  bounds,
  box,
  color,
  type CrudeTimeRange,
  DataType,
  dynamicWindow,
  id,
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
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

describe("line", () => {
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

    // The attribute locations of the line programs for the x and y of the start and end
    // sample of a segment, and of the samples before and after it.
    const LOC = {
      x0: 1,
      x1: 2,
      y0: 3,
      y1: 4,
      xBefore: 5,
      yBefore: 6,
      xAfter: 7,
      yAfter: 8,
    };
    // The location that says whether the line goes on before and after a segment.
    const JOINED = 9;
    // Edge segments hold ten float32 values each.
    const EDGE_STRIDE = 40;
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

    const isEdge = (d: Draw): boolean => d.pointers.get(LOC.x0)?.stride === EDGE_STRIDE;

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
      // its sample count. The draw holds every segment of the run but the first and
      // last.
      const runs = (): [number, number][] =>
        draws()
          .filter((d) => !isEdge(d))
          .map(({ args, pointers }) => {
            const before = pointers.get(LOC.xBefore);
            if (before == null) throw new Error("a draw read no x");
            return [before.offset / before.stride, Number(args[3]) + 3];
          });
      // The segment count of each draw of edge segments.
      const edges = (): number[] =>
        draws()
          .filter(isEdge)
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
        edges,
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
    // The runs of X1 and X2 are too short to draw from their series, so they draw as
    // edge segments only: two for the run of X1 and one for the run of X2.
    const RUN_EDGES = 3;
    // Runs long enough to draw their middle segments from their series.
    const X1_LONG = series([0, 1, 2, 3, 4], 0n, { start: 0, end: 100 });
    const Y1_LONG = series([10, 20, 30, 40, 50], 0n, { start: 0, end: 100 });
    const X2_LONG = series([5, 6, 7, 8, 9], 10n, { start: 100, end: 200 });
    const U8_LONG = new Series({
      data: new Uint8Array([40, 50, 60, 70, 80]),
      dataType: DataType.UINT8,
      alignment: 10n,
      timeRange: new TimeRange(100, 200),
    });

    it("should lay out its draw operations and make no draw call", () => {
      const m = mount([X1_LONG], [Y1_LONG]);
      const layout = m.line.layout({ ...PROPS, canvases: ["gl"], pointer: null });
      expect(layout.ops).not.toHaveLength(0);
      expect(m.draws()).toEqual([]);
    });

    it("should lay out no draw operations while hidden", () => {
      const m = mount([X1_LONG], [Y1_LONG], { visible: false });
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
        expect(m.edges()).toEqual([2]);
      });

      it("should draw the middle segments of a run from its series", () => {
        const m = mount([X1_LONG], [Y1_LONG]);
        lineTest.frame(m.line, PROPS);
        expect(m.draws().map((d) => d.args)).toEqual([
          [canvasTest.GL_ENUMS.TRIANGLE_STRIP, 0, 4, 2],
          [canvasTest.GL_ENUMS.TRIANGLE_STRIP, 0, 4, 2],
        ]);
        expect(m.runs()).toEqual([[0, 5]]);
        expect(m.edges()).toEqual([2]);
      });

      it("should point the samples around a segment one sample apart", () => {
        const m = mount([X1_LONG, X2_LONG], [Y1_LONG, U8_LONG]);
        lineTest.frame(m.line, PROPS);
        const quads = m
          .draws()
          .filter((d) => !isEdge(d))
          .flatMap(({ pointers }) => [
            [LOC.xBefore, LOC.x0, LOC.x1, LOC.xAfter].map((loc) => pointers.get(loc)),
            [LOC.yBefore, LOC.y0, LOC.y1, LOC.yAfter].map((loc) => pointers.get(loc)),
          ]);
        expect(quads).toHaveLength(4);
        for (const [first, ...rest] of quads)
          rest.forEach((p, i) => {
            expect(p?.buffer).toBe(first?.buffer);
            expect(p?.offset).toBe(
              (first?.offset ?? NaN) + (i + 1) * (first?.stride ?? NaN),
            );
          });
        expect(quads[3][0]?.type).toBe(canvasTest.GL_ENUMS.UNSIGNED_BYTE);
      });

      it("should draw the segment joining two domains with the edges of their runs", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        lineTest.frame(m.line, PROPS);
        expect(m.edges()).toEqual([RUN_EDGES + 1]);
        const upload = m.calls.filter((c) => c.op === "bufferData").at(-1);
        const values = Array.from(upload?.args[1] as Float32Array);
        // The join comes after the two edge segments of X1, and goes on into both runs.
        expect(values.slice(2 * 10, 3 * 10)).toEqual([
          1, 20, 2, 30, 5, 40, 6, 50, 1, 1,
        ]);
        const edge = m.draws().at(-1);
        const locs = [
          LOC.xBefore,
          LOC.yBefore,
          LOC.x0,
          LOC.y0,
          LOC.x1,
          LOC.y1,
          LOC.xAfter,
          LOC.yAfter,
          JOINED,
        ];
        expect(locs.map((loc) => edge?.pointers.get(loc)?.offset)).toEqual([
          0, 4, 8, 12, 16, 20, 24, 28, 32,
        ]);
      });

      it("should draw each run with the program of its y data type", () => {
        const m = mount([X1_LONG, X2_LONG], [Y1_LONG, U8_LONG]);
        lineTest.frame(m.line, PROPS);
        const programs = m.calls.flatMap((c, i) =>
          isDraw(c)
            ? [m.calls.slice(0, i).findLast((p) => p.op === "useProgram")?.args[0]]
            : [],
        );
        expect(programs).toHaveLength(3);
        expect(programs[0]).not.toBe(programs[1]);
        expect(m.edges()).toEqual([5]);
      });

      it("should not join two domains with time between them", () => {
        const late = { start: 200, end: 300 };
        const m = mount(
          [X1, series([5, 6], 10n, late)],
          [Y1, series([40, 50], 10n, late)],
        );
        lineTest.frame(m.line, PROPS);
        expect(m.edges()).toEqual([RUN_EDGES]);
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

        it("should join the runs of its domains", () => {
          const m = mountStretch();
          lineTest.frame(m.line, PROPS);
          expect(m.edges()).toEqual([RUN_EDGES + 1]);
        });

        it.each([
          { name: "x", key: "xSource" },
          { name: "y", key: "ySource" },
        ] as const)(
          "should not join its domains while its $name source loads",
          ({ key }) => {
            const m = mountStretch();
            m[key].status = telem.LOADING_STATUS;
            lineTest.frame(m.line, PROPS);
            expect(m.edges()).toEqual([RUN_EDGES]);
          },
        );
      });

      it("should set its half width and the drawing buffer size in device pixels", () => {
        const m = mount([X1], [Y1], { strokeWidth: 3 });
        m.recorder.resize(PROPS.region, 2);
        lineTest.frame(m.line, PROPS);
        const uniform = (name: string): unknown[] | undefined =>
          m.calls.findLast(
            (c) => (c.args[0] as { name?: string } | null)?.name === name,
          )?.args;
        expect(uniform("u_half_width")).toEqual([{ name: "u_half_width" }, 3]);
        expect(Array.from(uniform("u_viewport")?.[1] as number[])).toEqual([
          1600, 1200,
        ]);
      });

      // The shader compares each segment with its neighbors by distance, so the samples
      // that a run and its edge segments share must hold the same values.
      it.each([
        { beside: "distinct", x: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9], head: 3, tail: 3 },
        { beside: "equal", x: [0, 1, 2, 2, 4, 5, 6, 6, 8, 9], head: 4, tail: 4 },
      ])(
        "should place the samples at each end of a run as its edge segments do, with $beside samples beside them",
        ({ x, head, tail }) => {
          const time = { start: 0, end: 100 };
          const y = x.map((v) => 10 * v + 10);
          const m = mount([series(x, 0n, time)], [series(y, 0n, time)]);
          lineTest.frame(m.line, PROPS);
          const set = (name: string): unknown[] =>
            m.calls
              .filter((c) => (c.args[0] as { name?: string } | null)?.name === name)
              .map((c) => c.args[1]);
          // The edge segments place their samples in clip space themselves.
          expect(set("u_count")).toEqual([x.length, 0]);
          expect(set("u_head")).toEqual([head]);
          expect(set("u_tail")).toEqual([tail]);
          const ends = Array.from(set("u_ends")[0] as Float32Array);
          const upload = m.calls.filter((c) => c.op === "bufferData").at(-1);
          const edges = Array.from(upload?.args[1] as Float32Array);
          // The first edge segment holds samples 0 to 2 from its start, and the last
          // holds samples 7 to 9 from the sample before it.
          expect(ends.slice(0, 6)).toEqual(edges.slice(2, 8));
          expect(ends.slice(10)).toEqual(edges.slice(10, 16));
          expect(ends.slice(6, 10)).toEqual([x[3], y[3], x[6], y[6]]);
        },
      );

      it("should blend premultiplied color only while it draws", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        const from = m.calls.length;
        lineTest.frame(m.line, PROPS);
        const ops = m.calls.slice(from).map((c) => c.op);
        const blend = m.calls
          .slice(from)
          .filter(
            (c) => c.op.startsWith("blend") || c.args[0] === canvasTest.GL_ENUMS.BLEND,
          );
        expect(blend.map((c) => [c.op, ...c.args])).toEqual([
          ["enable", canvasTest.GL_ENUMS.BLEND],
          ["blendEquation", canvasTest.GL_ENUMS.FUNC_ADD],
          [
            "blendFunc",
            canvasTest.GL_ENUMS.ONE,
            canvasTest.GL_ENUMS.ONE_MINUS_SRC_ALPHA,
          ],
          ["disable", canvasTest.GL_ENUMS.BLEND],
        ]);
        expect(ops.indexOf("blendFunc")).toBeLessThan(
          ops.indexOf("drawArraysInstanced"),
        );
        expect(ops.lastIndexOf("disable")).toBeGreaterThan(
          ops.lastIndexOf("drawArraysInstanced"),
        );
      });

      it("should read no attribute location and keep one vertex array per program", () => {
        const m = mount([X1_LONG], [Y1_LONG]);
        const from = m.calls.length;
        for (let i = 0; i < 3; i++) lineTest.frame(m.line, PROPS);
        const after = m.calls.slice(from);
        expect(m.calls.filter((c) => c.op === "getAttribLocation")).toEqual([]);
        expect(m.calls.filter((c) => c.op === "createVertexArray")).toHaveLength(2);
        // Each render binds a vertex array for its pass and its edge segments, then
        // unbinds.
        const binds = after.filter((c) => c.op === "bindVertexArray");
        expect(binds.filter((c) => c.args[0] != null)).toHaveLength(6);
        expect(binds.at(-1)?.args).toEqual([null]);
      });

      it("should never read past the samples of a buffer", () => {
        const N = 8000;
        const RANGE = { start: 0, end: 100 };
        const ramp = Array.from({ length: N }, (_, i) => i);
        const y = ramp.map((i) => (i % 997 === 3 ? NaN : Math.sin(i / 10)));
        const m = mount([series(ramp, 0n, RANGE)], [series(y, 0n, RANGE)]);
        m.xSource.sorted = true;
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

      describe("non-finite samples", () => {
        const RANGE = { start: 0, end: 100 };
        const mountRuns = (x: number[], y: number[], yAlignment = 0n) => {
          const m = mount([series(x, 0n, RANGE)], [series(y, yAlignment, RANGE)]);
          lineTest.frame(m.line, PROPS);
          return m;
        };
        const runs = (x: number[], y: number[], yAlignment = 0n) =>
          mountRuns(x, y, yAlignment).runs();
        const indices = (count: number): number[] =>
          Array.from({ length: count }, (_, i) => i);

        it("should start the draw of each finite run one sample after its first", () => {
          const m = mountRuns(indices(10), [0, 1, 2, 3, NaN, 5, 6, 7, 8, 9]);
          expect(
            m
              .draws()
              .filter((d) => !isEdge(d))
              .map((d) => [d.pointers.get(LOC.x0)?.offset, d.args[3]]),
          ).toEqual([
            [4, 1],
            [24, 2],
          ]);
        });

        it("should leave a gap at a NaN y sample", () => {
          expect(runs(indices(9), [10, 20, 30, 40, NaN, 60, 70, 80, 90])).toEqual([
            [0, 4],
            [5, 4],
          ]);
        });

        it("should leave a gap at an infinite x or y sample", () => {
          const x = [0, 1, 2, 3, 4, Infinity, 6, 7, 8, 9, 10];
          const y = [1, 2, 3, 4, 5, 6, -Infinity, 8, 9, 10, 11];
          expect(runs(x, y)).toEqual([
            [0, 5],
            [7, 4],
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
          const x = [0, 1, 2, 3, 4, Infinity, 6];
          expect(runs(x, [10, 11, 12, 13, 14, 15], 1n)).toEqual([[1, 4]]);
        });
      });

      it("should build its vertex arrays and upload its series again after a restore", () => {
        const RANGE = { start: 0, end: 100 };
        const m = mount(
          [series([0, 1, 2, 3], 0n, RANGE)],
          [series([1, 2, 3, 4], 0n, RANGE)],
        );
        const uploads = (from: number): string[] =>
          m.calls
            .slice(from)
            .map((c) => c.op)
            .filter((op) => op === "createBuffer" || op === "bufferData");
        lineTest.frame(m.line, PROPS);
        const restored = m.calls.length;
        m.recorder.restore();
        lineTest.frame(m.line, PROPS);
        // The corners of each program's quad, the x and y series, then the edge
        // segments.
        expect(uploads(restored)).toEqual([
          "createBuffer",
          "bufferData",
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
        // One edge segment for the run of each domain, and none joining them.
        expect(m.edges()).toEqual([2]);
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
      // Series upload as static draws or sub data, and the stroke and edge buffers as
      // dynamic draws. A growing series first sizes its buffer with a static draw.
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
        const called = m.calls.length;
        // A complete group reduced again would upload the change.
        (y.data as Float32Array)[0] = 1000;
        write(x, indexes(N / 2, N / 2 + 10));
        const tail = indexes(N / 2, N / 2 + 9).map(wave);
        write(y, [...tail, -5]);
        lineTest.frame(m.line, showing(0, N - 1));
        // The tail is a run of two samples, too short to draw from its series. It draws
        // as one edge segment, after the first and last segment of the groups and the
        // segment that joins them to the tail, so it needs no buffer.
        expect(m.runs().slice(ran)).toEqual([[0, N / 16]]);
        expect(m.edges().at(-1)).toBe(4);
        expect(uploads(m).slice(before)).toEqual([]);
        expect(m.calls.slice(called).filter((c) => c.op === "createBuffer")).toEqual(
          [],
        );
        write(x, indexes(N / 2 + 10, N / 2 + 16));
        write(y, indexes(N / 2 + 10, N / 2 + 16).map(wave));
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
      const mountSorted = (sorted: boolean) => {
        const m = mount([ramp()], [ramp()]);
        m.xSource.sorted = sorted;
        return m;
      };
      it("should draw only the samples in view of an ascending x", () => {
        const m = mountSorted(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        expect(m.runs()).toEqual([[49_152, 1024]]);
      });

      it("should draw more samples as the view widens", () => {
        const m = mountSorted(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        lineTest.frame(m.line, showing(50_000, 50_700));
        expect(m.runs().at(-1)?.[1]).toBe(2048);
      });

      it("should move the samples it draws as the view pans", () => {
        const m = mountSorted(true);
        lineTest.frame(m.line, showing(50_000, 50_100));
        lineTest.frame(m.line, showing(60_000, 60_100));
        expect(m.runs().at(-1)).toEqual([59_392, 1024]);
      });

      it("should draw every sample of an x not known to ascend", () => {
        const m = mountSorted(false);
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
        m.xSource.sorted = true;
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
      now: () => TimeStamp.now(),
    };
    afterAll(async () => await feed.close());

    const COUNT = 10_000;
    const SPIKE = 10;

    // Writes COUNT samples one millisecond apart. Data sample i holds sin(i / 100), or
    // SPIKE at spikeAt.
    const writeChannels = async (spikeAt?: number) => {
      const { time, data } = await createChannels();
      const start = TimeStamp.seconds(1_000_000);
      await synnax.write(start, {
        [time]: Array.from({ length: COUNT }, (_, i) =>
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
      return ops.length - line.chain(ops).joined.filter(Boolean).length;
    };

    // Writes count samples spaced by step from start in one writer session.
    const writeRun = async (
      keys: { time: channel.Key; data: channel.Key },
      start: TimeStamp,
      count: number,
      step: TimeSpan,
    ): Promise<void> => {
      const writer = await synnax.openWriter({
        start,
        channels: [keys.time, keys.data],
      });
      const BATCH = 100;
      for (let i = 0; i < count; i += BATCH) {
        const n = Math.min(BATCH, count - i);
        await writer.write({
          [keys.time]: Array.from({ length: n }, (_, k) => start.add(step.mult(i + k))),
          [keys.data]: new Float32Array(n).fill(i),
        });
      }
      await writer.close();
    };

    const createChannels = async () => {
      const time = await synnax.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      const data = await synnax.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: time.key,
      });
      return { time: time.key, data: data.key };
    };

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
      const keys = await createChannels();
      const count = 200;
      // Samples sparser than the read back's detail, so no tile of it reduces them.
      const step = TimeSpan.milliseconds(4);
      const start = TimeStamp.now().sub(TimeSpan.seconds(10));
      const live = createWindowed(keys.data, dynamicWindow(TimeSpan.seconds(60)));
      await settle(live.x, live.y);
      await writeRun(keys, start, count, step);
      await writeRun(keys, start.add(TimeSpan.seconds(1)), count, step);
      await until([live.y], () => live.y.value().data[1].length === 2 * count);
      expect(linesOf(live.x, live.y)).toBe(2);
      live.x.cleanup();
      live.y.cleanup();
      const end = start.add(TimeSpan.seconds(2));
      const reloaded = synnax.openFeed();
      const read = createPair(keys.data, new TimeRange(start, end), {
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
      const keys = await createChannels();
      const count = 100;
      const step = TimeSpan.milliseconds(10);
      const start = TimeStamp.now();
      // The pause is longer than a raw block, so the samples after it start another.
      const resumed = start.add(TimeSpan.seconds(70));
      const live = createWindowed(keys.data, dynamicWindow(TimeSpan.seconds(100)));
      await settle(live.x, live.y);
      const writer = await synnax.openWriter({
        start,
        channels: [keys.time, keys.data],
      });
      for (const from of [start, resumed])
        await writer.write({
          [keys.time]: Array.from({ length: count }, (_, k) => from.add(step.mult(k))),
          [keys.data]: new Float32Array(count).fill(1),
        });
      await writer.close();
      await until([live.y], () => live.y.value().data[1].length === 2 * count);
      expect(live.y.value().data[1].series.length).toBeGreaterThan(1);
      expect(linesOf(live.x, live.y)).toBe(1);
      live.x.cleanup();
      live.y.cleanup();
      const reloaded = synnax.openFeed();
      const read = createPair(
        keys.data,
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
      const keys = await createChannels();
      const count = 7_000;
      const live = createWindowed(keys.data, dynamicWindow(TimeSpan.seconds(100)));
      await settle(live.x, live.y);
      await writeRun(keys, TimeStamp.now(), count, TimeSpan.milliseconds(10));
      await until([live.y], () => live.y.value().data[1].length === count);
      expect(live.y.value().data[1].series.length).toBeGreaterThan(1);
      expect(linesOf(live.x, live.y)).toBe(1);
      live.x.cleanup();
      live.y.cleanup();
    });
  });
});
