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
      const draws = (): [number, number][] =>
        calls
          .filter((c) => c.op === "drawArraysInstanced")
          .map((c) => [Number(c.args[0]), Number(c.args[2])]);
      const strips = (): [number, number][] =>
        calls
          .filter(
            (c) =>
              c.op === "drawArraysInstanced" &&
              c.args[0] === canvasTest.GL_ENUMS.LINE_STRIP,
          )
          .map((c) => [Number(c.args[1]), Number(c.args[2])]);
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
        strips,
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

    it("should keep a source that takes the props of a new spec in place", () => {
      const m = mount([X1], [Y1]);
      m.line.render(PROPS);
      const cleanup = vi.spyOn(m.xSource, "cleanup");
      const x = sourceSpec(m.xSource);
      m.update({ x: { ...x, props: { ...x.props, window: 1 } } });
      m.line.render(PROPS);
      expect(cleanup).not.toHaveBeenCalled();
    });

    it("should pass the x range the region shows to its sources", () => {
      const m = mount([X1], [Y1]);
      const values = [vi.spyOn(m.xSource, "value"), vi.spyOn(m.ySource, "value")];
      const x = scale.Transform.scale<number>(100, 300).scale(0, 1);
      const props: line.LineProps = { ...PROPS, dataToDecimalScale: new scale.XY(x) };
      m.line.render(props);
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
        m.line.render(spanned(span));
        expect(value.mock.calls[0][0]?.span).toEqual(span);
      });

      it("should clip its draw to its span", () => {
        const m = mount([X1], [Y1]);
        m.line.render(spanned({ lower: -Infinity, upper: 1 }));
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
        expect(() => m.line.render(spanned({ lower: -Infinity, upper: 1 }))).toThrow(
          "draw failed",
        );
        expect(clear).toHaveBeenCalledOnce();
      });

      it("should not clip a line that spans every value", () => {
        const m = mount([X1], [Y1]);
        m.line.render(spanned(bounds.INFINITE));
        expect(m.recorder.scissorCalls).toEqual([]);
      });

      it("should draw nothing but read its span when its span holds no time", () => {
        const m = mount([X1], [Y1]);
        const value = vi.spyOn(m.xSource, "value");
        const span = { lower: 1, upper: 1 };
        m.line.render(spanned(span));
        expect(m.draws()).toEqual([]);
        expect(value.mock.calls[0][0]?.span).toEqual(span);
        expect(m.line.loading).toBe(false);
      });

      it("should find no drawn point for a target outside its span", () => {
        const m = mount([X1], [Y1]);
        const props = spanned({ lower: -Infinity, upper: 1.5 });
        m.line.render(props);
        expect(m.line.findDrawnByXValue(props, 1.6).value.x).toBeNaN();
      });

      it("should find the nearest drawn point inside its span", () => {
        const m = mount([X1], [Y1]);
        const props = spanned({ lower: -Infinity, upper: 1.5 });
        m.line.render(props);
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
        m.line.render(showing(100, 300));
        vi.advanceTimersByTime(150);
        m.line.render(showing(100, 300));
        return m;
      };

      it("should give its sources points once a zoom holds", () => {
        const m = mountSpied();
        m.line.render(showing(100, 300));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(149);
        m.line.render(showing(100, 300));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(1);
        m.line.render(showing(100, 300));
        expect(m.lastPoints()).toBe(800);
      });

      it("should give its sources points for a pan at once", () => {
        const m = settled();
        m.line.render(showing(200, 400));
        expect(m.lastPoints()).toBe(800);
      });

      it("should wait again for a zoom to hold", () => {
        const m = settled();
        m.line.render(showing(100, 150));
        expect(m.lastPoints()).toBeUndefined();
        vi.advanceTimersByTime(150);
        m.line.render(showing(100, 150));
        expect(m.lastPoints()).toBe(800);
      });

      it("should size points by the y aggregation and groups per column", () => {
        const m = mountSpied({ groupsPerColumn: 1 });
        m.ySource.aggregation = "average";
        m.line.render(showing(100, 300));
        vi.advanceTimersByTime(150);
        m.line.render(showing(100, 300));
        expect(m.lastPoints()).toBe(800);
        const coarse = settled({ groupsPerColumn: 1 / 4 });
        expect(coarse.lastPoints()).toBe(400);
      });

      it("should stop its settle timer when deleted", () => {
        const m = mountSpied();
        m.line.render(showing(100, 300));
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
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report fetching while a source loads and data draws", () => {
        const m = mount([X1], [Y1]);
        m.xSource.status = telem.LOADING_STATUS;
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, true]);
      });

      it("should report neither while it has no data and hides loading", () => {
        const m = mount([X1], [], { loadingHidden: true });
        m.ySource.status = telem.LOADING_STATUS;
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report fetching for a load after the first, with no data", () => {
        const m = mount([X1], []);
        m.line.render(PROPS);
        m.ySource.status = telem.LOADING_STATUS;
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, true]);
      });

      it("should report loading for the first load of a new source", () => {
        const m = mount([X1], []);
        m.line.render(PROPS);
        const y = createSource([]);
        y.status = telem.LOADING_STATUS;
        m.update({ y: sourceSpec(y) });
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report loading for the first load of a spec a source takes in place", () => {
        const m = mount([X1], []);
        m.line.render(PROPS);
        const y = sourceSpec(m.ySource);
        m.ySource.status = telem.LOADING_STATUS;
        m.update({ y: { ...y, props: { ...y.props, window: 1 } } });
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([true, false]);
      });

      it("should report neither once its sources leave loading", () => {
        const m = mount([X1], []);
        m.ySource.status = status.create({ variant: "error", message: "failed" });
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report neither while hidden", () => {
        const m = mount([X1], []);
        m.ySource.status = telem.LOADING_STATUS;
        m.line.render(PROPS);
        m.hide();
        m.line.render(PROPS);
        expect([m.line.loading, m.line.fetching]).toEqual([false, false]);
      });

      it("should report the state of its last render without a read", () => {
        const m = mount([X1], []);
        m.ySource.status = telem.LOADING_STATUS;
        m.line.render(PROPS);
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
        m.line.render(PROPS);
        const drawn = m.calls.filter((c) => c.op === "drawArraysInstanced");
        const vertices = drawn.reduce(
          (n, c) => n + Number(c.args[2]) * Number(c.args[3]),
          0,
        );
        const uploads = m.calls.filter((c) => c.op === "bufferData");
        const { outside } = m.recorder.stats.read();
        expect(outside).toMatchObject({
          draws: drawn.length,
          vertices,
          uploads: uploads.length,
        });
        expect(outside.created).toBe(
          m.calls.filter((c) => c.op === "createBuffer").length,
        );
      });

      it("should draw one strip per domain and no bridge for a single domain", () => {
        const m = mount([X1], [Y1]);
        m.line.render(PROPS);
        expect(m.draws()).toEqual([[canvasTest.GL_ENUMS.LINE_STRIP, 3]]);
      });

      it("should draw a bridge between the strips of two domains", () => {
        const m = mount([X1, X2], [Y1, Y2]);
        m.line.render(PROPS);
        expect(m.draws()).toEqual([
          [canvasTest.GL_ENUMS.LINE_STRIP, 3],
          [canvasTest.GL_ENUMS.LINE_STRIP, 2],
          [canvasTest.GL_ENUMS.LINES, 2],
        ]);
        const upload = m.calls.filter((c) => c.op === "bufferData").at(-1);
        expect(Array.from(upload?.args[1] as Float32Array)).toEqual([2, 30, 5, 40]);
      });

      it("should draw each strip with the program of its y data type", () => {
        const u8 = new Series({
          data: new Uint8Array([40, 50]),
          dataType: DataType.UINT8,
          alignment: 10n,
          timeRange: new TimeRange(100, 200),
        });
        const m = mount([X1, X2], [Y1, u8]);
        m.line.render(PROPS);
        const programs = m.calls.flatMap((c, i) =>
          c.op === "drawArraysInstanced" && c.args[0] === canvasTest.GL_ENUMS.LINE_STRIP
            ? [m.calls.slice(0, i).findLast((p) => p.op === "useProgram")?.args[0]]
            : [],
        );
        expect(programs).toHaveLength(2);
        expect(programs[0]).not.toBe(programs[1]);
        expect(m.draws().at(-1)).toEqual([canvasTest.GL_ENUMS.LINES, 2]);
      });

      it("should draw no bridge between two domains with time between them", () => {
        const late = { start: 200, end: 300 };
        const m = mount(
          [X1, series([5, 6], 10n, late)],
          [Y1, series([40, 50], 10n, late)],
        );
        m.line.render(PROPS);
        expect(m.draws()).toEqual([
          [canvasTest.GL_ENUMS.LINE_STRIP, 3],
          [canvasTest.GL_ENUMS.LINE_STRIP, 2],
        ]);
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

        it("should draw a bridge between the strips of its domains", () => {
          const m = mountStretch();
          m.line.render(PROPS);
          expect(m.draws().at(-1)).toEqual([canvasTest.GL_ENUMS.LINES, 2]);
        });

        it.each([
          { name: "x", key: "xSource" },
          { name: "y", key: "ySource" },
        ] as const)("should draw no bridge while its $name source loads", ({ key }) => {
          const m = mountStretch();
          m[key].status = telem.LOADING_STATUS;
          m.line.render(PROPS);
          expect(m.draws()).toEqual([
            [canvasTest.GL_ENUMS.LINE_STRIP, 3],
            [canvasTest.GL_ENUMS.LINE_STRIP, 2],
          ]);
        });
      });

      it("should draw a fractional stroke width as the next whole width", () => {
        const m = mount([X1], [Y1], { strokeWidth: 1.5 });
        m.line.render(PROPS);
        const instances = m.calls
          .filter((c) => c.op === "drawArraysInstanced")
          .map((c) => c.args[3]);
        expect(instances).toEqual([10]);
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
        // Draws x on clock 1 against y on clock 2, and returns the strips drawn.
        const strips = (
          x: number[],
          xSeconds: number[],
          y: number[],
          ySeconds: number[],
        ) => {
          const m = mount([onClock(x, 1)], [onClock(y, 2)]);
          m.xSource.time = stamps(xSeconds, 1);
          m.ySource.time = stamps(ySeconds, 2);
          m.line.render(PROPS);
          return m.strips();
        };

        it("should draw one point per y sample with the x held at its stamp", () => {
          expect(
            strips([10, 20, 30], [1, 2, 3], [1, 2, 3, 4], [1, 1.5, 2, 2.5]),
          ).toEqual([[0, 4]]);
        });

        it("should join the y samples after the last x stamp to the line", () => {
          const m = mount([onClock([10, 20], 1)], [onClock([1, 2, 3, 4], 2)]);
          m.xSource.time = stamps([1, 2], 1);
          m.ySource.time = stamps([1, 1.5, 2, 2.5], 2);
          m.line.render(PROPS);
          expect(m.draws()).toEqual([
            [canvasTest.GL_ENUMS.LINE_STRIP, 3],
            [canvasTest.GL_ENUMS.LINES, 2],
          ]);
        });

        it("should leave a gap at a y sample past the hold limit of x", () => {
          expect(
            strips(
              [1, 2, 3, 80, 90],
              [1, 2, 3, 8, 9],
              [0, 0, 0, 0, 0],
              [3, 5, 6.5, 8, 9],
            ),
          ).toEqual([
            [0, 2],
            [3, 2],
          ]);
        });

        it("should draw nothing while the time of x is unknown", () => {
          const m = mount([onClock([10, 20], 1)], [onClock([1, 2], 2)]);
          m.ySource.time = stamps([1, 2], 2);
          m.line.render(PROPS);
          expect(m.strips()).toEqual([]);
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
            m.line.render(PROPS);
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

          // Returns the strips of a render.
          const rendered = (m: ReturnType<typeof mount>) => {
            const before = m.strips().length;
            m.line.render(PROPS);
            return m.strips().slice(before);
          };

          it("should hold x's look-back for the y samples before x's first sample", () => {
            const m = mountBack([0, 0.5, 1]);
            expect(rendered(m)).toEqual([[2, 2]]);
            expect(rendered(m)).toEqual([[0, 4]]);
            expect(m.line.findByXValue(PROPS, 9).value).toEqual({ x: 9, y: 1 });
          });

          it("should widen x's bounds to the look-back values that y holds", () => {
            const m = mountBack([0, 0.5, 1]);
            m.line.render(PROPS);
            expect(m.line.xBounds().bounds).toEqual({ lower: 9, upper: 30 });
          });

          it("should keep x's bounds when the look-back is past its hold limit", () => {
            const m = mountBack([0, 0.1, 0.2]);
            m.line.render(PROPS);
            expect(m.line.xBounds().bounds).toEqual({ lower: 10, upper: 30 });
          });

          it("should narrow x's bounds when a new look-back holds no y sample", () => {
            const m = mountBack([0, 0.5, 1]);
            m.line.render(PROPS);
            expect(m.line.xBounds().bounds).toEqual({ lower: 9, upper: 30 });
            m.xSource.lookBack = {
              ...m.xSource.lookBack!,
              time: stamps([0, 0.1, 0.2], 1),
            };
            expect(m.line.xBounds().bounds).toEqual({ lower: 10, upper: 30 });
          });

          it("should leave a gap where x's look-back is past its hold limit", () => {
            const m = mountBack([0, 0.1, 0.2]);
            m.line.render(PROPS);
            expect(rendered(m)).toEqual([[2, 2]]);
          });

          it("should ask x for its look-back only while it holds x", () => {
            const lookBacks = (m: ReturnType<typeof mount>) => {
              const value = vi.spyOn(m.xSource, "value");
              m.line.render(PROPS);
              m.line.render(PROPS);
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

            // x stops for 14 s after 6 s, so the y sample at 10 s is past the hold
            // limit of 3 s and holds NaN. x resumes before its last stamp, so the NaN
            // sits inside one op.
            const mountGap = () => {
              const m = mount(
                [onClock([10, 20, 30, 40, 50, 60, 70, 80], 1)],
                [onClock([1, 2, 3, 4, 5, 6, 100, 8], 2)],
              );
              m.xSource.time = stamps([1, 2, 3, 4, 5, 6, 20, 21], 1);
              m.ySource.time = stamps([1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 10, 20.5], 2);
              return m;
            };

            it("should find the first point of x after the y samples before it", () => {
              const m = mountLate();
              expect(m.line.findByXValue(PROPS, 10).value).toEqual({ x: 10, y: 3 });
            });

            it("should find the first point of x after a gap past its limit", () => {
              const m = mountGap();
              expect(m.line.findByXValue(PROPS, 65).value).toEqual({ x: 70, y: 8 });
            });

            it("should take the last point of x for a target past every sample", () => {
              // The y sample at 30 s is past the hold limit of x's last sample.
              const m = mount(
                [onClock([10, 20, 30, 40], 1)],
                [onClock([1, 2, 3, 4, 5], 2)],
              );
              m.xSource.time = stamps([1, 2, 3, 4], 1);
              m.ySource.time = stamps([1.5, 2.5, 3.5, 4.5, 30], 2);
              expect(m.line.findByXValue(PROPS, 40.01).value).toEqual({ x: 40, y: 4 });
            });

            it("should find the drawn point nearest a target across a gap", () => {
              const m = mountGap();
              m.line.render(PROPS);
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
            m.line.render(PROPS);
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
            m.line.render(PROPS);
            const built = (x.mock.results[0].value as MultiSeries).series;
            expect(built.map((s) => s.refCount)).toEqual([1, 1]);
            m.xSource.stamps = true;
            m.line.render(PROPS);
            expect(built.map((s) => s.refCount)).toEqual([0, 0]);
          });

          it("should draw y at its own stamps before the first stamp of x", () => {
            const m = mountTime([6, 7, 8, 9, 10]);
            m.line.render(showing(0, 11));
            expect(m.strips()).toEqual([[0, 10]]);
          });

          it("should draw y across a pause of x past its hold limit", () => {
            const m = mountTime([1, 2, 3, 8, 9, 10]);
            m.line.render(showing(0, 11));
            expect(m.strips()).toEqual([[0, 10]]);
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
            m.line.render(showing(0, 11));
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
        const strips = (x: number[], y: number[], yAlignment = 0n) => {
          const m = mount([series(x, 0n, RANGE)], [series(y, yAlignment, RANGE)]);
          m.line.render(PROPS);
          return m.strips();
        };

        it("should leave a gap at a NaN y sample", () => {
          expect(strips([0, 1, 2, 3, 4], [10, 20, NaN, 40, 50])).toEqual([
            [0, 2],
            [3, 2],
          ]);
        });

        it("should leave a gap at an infinite x or y sample", () => {
          expect(
            strips([0, 1, 2, 3, Infinity, 5, 6], [1, 2, -Infinity, 4, 5, 6, 7]),
          ).toEqual([
            [0, 2],
            [5, 2],
          ]);
        });

        it("should draw nothing for a finite sample between two NaN samples", () => {
          expect(strips([0, 1, 2, 3], [NaN, 1, NaN, 2])).toEqual([]);
        });

        it("should draw nothing when every sample is NaN", () => {
          expect(strips([0, 1, 2], [NaN, NaN, NaN])).toEqual([]);
        });

        it("should find a non-finite x sample through the x offset", () => {
          // x starts one sample before y, so the strip begins at x[1].
          expect(strips([0, 1, 2, 3, Infinity, 5], [10, 11, 12, 13, 14], 1n)).toEqual([
            [0, 3],
          ]);
        });
      });

      it("should upload its series and stroke buffer again after a restore", () => {
        const RANGE = { start: 0, end: 100 };
        const m = mount([series([0, 1, 2], 0n, RANGE)], [series([1, 2, 3], 0n, RANGE)]);
        const uploads = (from: number): string[] =>
          m.calls
            .slice(from)
            .map((c) => c.op)
            .filter((op) => op === "createBuffer" || op === "bufferData");
        m.line.render(PROPS);
        const restored = m.calls.length;
        m.recorder.restore();
        m.line.render(PROPS);
        expect(uploads(restored)).toEqual([
          "createBuffer",
          "bufferData",
          "createBuffer",
          "bufferData",
          "createBuffer",
          "bufferData",
        ]);
      });

      it("should not bridge two domains across an infinite sample", () => {
        const y1 = series([10, 20, Infinity], 0n, { start: 0, end: 100 });
        const m = mount([X1, X2], [y1, Y2]);
        m.line.render(PROPS);
        expect(m.draws()).toEqual([
          [canvasTest.GL_ENUMS.LINE_STRIP, 2],
          [canvasTest.GL_ENUMS.LINE_STRIP, 2],
        ]);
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
      // Series upload as static draws or sub data, and the stroke and bridge buffers as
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
        m.line.render(showing(0, N - 1));
        // 10 samples per pixel at 2 pixels per group rounds down to groups of 16.
        expect(m.strips()).toEqual([[0, 2 * (N / 16)]]);
        expect(uploads(m).every((u) => u.length < N)).toBe(true);
      });

      it("should draw full resolution when a group holds under two samples", () => {
        const m = mount([ramp(N)], [waves(N)]);
        m.line.render(showing(0, N - 1));
        m.line.render(showing(0, 100));
        expect(m.strips().at(-1)).toEqual([0, N]);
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
        m.line.render(showing(-N, N - 1));
        expect(m.strips()).toEqual([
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
        m.line.render(showing(0, N - 1));
        expect(m.strips()).toEqual([[0, N / 16]]);
        const before = uploads(m).length;
        // A complete group reduced again would upload the change.
        (y.data as Float32Array)[0] = 1000;
        write(x, indexes(N / 2, N / 2 + 10));
        const tail = indexes(N / 2, N / 2 + 9).map(wave);
        write(y, [...tail, -5]);
        m.line.render(showing(0, N - 1));
        expect(m.strips().slice(-2)).toEqual([
          [0, N / 16],
          [0, 3],
        ]);
        const top = N / 2 + tail.indexOf(Math.max(...tail));
        const [xs, ys] = uploads(m).slice(before);
        // The tail starts at the last complete point.
        expect(xs).toEqual([Math.max(...uploads(m)[before - 2]), top, N / 2 + 9]);
        expect(ys.slice(1)).toEqual([Math.fround(Math.max(...tail)), -5]);
        write(x, indexes(N / 2 + 10, N / 2 + 16));
        write(y, indexes(N / 2 + 10, N / 2 + 16).map(wave));
        const grown = uploads(m).length;
        m.line.render(showing(0, N - 1));
        expect(
          uploads(m)
            .slice(grown)
            .map((u) => u.length),
        ).toEqual([2, 2]);
      });

      it("should release its reduced series when deleted", () => {
        const m = mount([ramp(N)], [waves(N)]);
        m.line.render(showing(0, N - 1));
        expect(deletes(m)).toBe(0);
        m.remove();
        expect(deletes(m)).toBe(2);
      });

      it("should reduce by its y source's aggregation and groups per column", () => {
        const decimated = mount([ramp(N)], [waves(N)]);
        decimated.ySource.aggregation = "decimate";
        decimated.line.render(showing(0, N - 1));
        expect(decimated.strips()).toEqual([[0, N / 16]]);
        const fine = mount([ramp(N)], [waves(N)], { groupsPerColumn: 1 });
        fine.line.render(showing(0, N - 1));
        expect(fine.strips()).toEqual([[0, 2 * (N / 8)]]);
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
        m.line.render(showing(0, N - 1));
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
      // The sample each draw's x attribute starts at.
      const firstSamples = (m: ReturnType<typeof mount>): number[] =>
        m.calls
          .filter((c) => c.op === "vertexAttribPointer" && c.args[1] === 1)
          .filter((_, i) => i % 2 === 0)
          .map((c) => Number(c.args[5]) / 4);

      it("should draw only the samples in view of an ascending x", () => {
        const m = mountStamps(true);
        m.line.render(showing(50_000, 50_100));
        expect(m.strips()).toEqual([[0, 1024]]);
        expect(firstSamples(m)).toEqual([49_152]);
      });

      it("should draw more samples as the view widens", () => {
        const m = mountStamps(true);
        m.line.render(showing(50_000, 50_100));
        m.line.render(showing(50_000, 50_700));
        expect(m.strips().at(-1)).toEqual([0, 2048]);
      });

      it("should move the samples it draws as the view pans", () => {
        const m = mountStamps(true);
        m.line.render(showing(50_000, 50_100));
        m.line.render(showing(60_000, 60_100));
        expect(m.strips().at(-1)).toEqual([0, 1024]);
        expect(firstSamples(m).at(-1)).toBe(59_392);
      });

      it("should draw every sample of an x not known to ascend", () => {
        const m = mountStamps(false);
        m.line.render(showing(50_000, 50_100));
        expect(m.strips()).toEqual([[0, N]]);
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
        m.line.render(PROPS);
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
          m.line.render(props);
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
          m.line.render(props);
          expect(m.line.findByXValue(props, -1).value).toEqual({ x: -1, y: 10 });
          expect(m.line.findByXValue(props, 0.6).value.x).toBeNaN();
          expect(m.line.findDrawnByXValue(props, -0.6).value).toEqual({ x: -1, y: 10 });
          expect(m.line.findDrawnByXValue(props, 0.6).value.x).toBeNaN();
        });
      });
    });

    describe("opacity", () => {
      const lineColor = (opacity: number): number[] => {
        const m = mount([X1], [Y1], { opacity });
        m.line.render(PROPS);
        const set = m.calls.find((c) => c.op === "uniform4fv");
        if (set == null) throw new Error("the line set no color");
        return [...(set.args[1] as Iterable<number>)];
      };

      it("should draw a faded line in an opaque color unlike its own", () => {
        const faded = lineColor(0.25);
        expect(faded).not.toEqual(lineColor(1));
        expect(faded[3]).toBeCloseTo(1);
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
        m.line.render(props);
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
        m.line.render(BURSTY_PROPS);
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
        m.line.render(props);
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

    // Returns the separate lines the sources draw: their ops less the bridges that join
    // them.
    const linesOf = (x: telem.ChannelData, y: telem.ChannelData): number => {
      const { data, stretches } = y.value();
      const ops = drawn(x.value().data[1], data[1], stretches);
      return ops.length - line.bridgeVertices(ops, scale.XY.IDENTITY).length / 4;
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

    it("should draw one point per y sample of an XY line on two clocks", async () => {
      const xKeys = await createChannels();
      const yKeys = await createChannels();
      const start = TimeStamp.seconds(2_000_000);
      const at = (n: number, step: TimeSpan) =>
        Array.from({ length: n }, (_, i) => start.add(step.mult(i)));
      await synnax.write(start, {
        [xKeys.time]: at(10, TimeSpan.seconds(1)),
        [xKeys.data]: Array.from({ length: 10 }, (_, i) => i),
      });
      await synnax.write(start, {
        [yKeys.time]: at(20, TimeSpan.milliseconds(500)),
        [yKeys.data]: Array.from({ length: 20 }, (_, i) => i),
      });
      const window = staticWindow(
        new TimeRange(start, start.add(TimeSpan.seconds(10))),
      );
      const { gl, calls } = canvasTest.createGL();
      const recorder = canvasTest.record();
      (recorder as { gl: unknown }).gl = gl;
      const props: line.LineProps = {
        region: box.construct(0, 0, 800, 600),
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(0, 10).scale(0, 1),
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
                channel: xKeys.data,
                xChannel: xKeys.data,
                window,
              }),
              y: telem.channelData({
                channel: yKeys.data,
                xChannel: xKeys.data,
                window,
              }),
              color: color.construct("#ff0000"),
            },
          },
        },
      });
      const plotted = h.child<line.Line>("line");
      // The y samples up to x's last stamp draw in strips, and a bridge joins the last.
      await vi.waitFor(
        () => {
          calls.length = 0;
          plotted.render(props);
          const strips = calls.filter(
            (c) =>
              c.op === "drawArraysInstanced" &&
              c.args[0] === canvasTest.GL_ENUMS.LINE_STRIP,
          );
          expect(math.sum(strips.map((c) => Number(c.args[2])))).toBe(19);
        },
        { timeout: 10_000 },
      );
      // y samples every 0.5 s hold the x sample of each whole second.
      expect(
        Array.from({ length: 10 }, (_, k) => plotted.findByXValue(props, k).value),
      ).toEqual(Array.from({ length: 10 }, (_, k) => ({ x: k, y: 2 * k })));
    });

    it("should hold x's sample from before the window at the left edge", async () => {
      const xKeys = await createChannels();
      const yKeys = await createChannels();
      const start = TimeStamp.seconds(3_000_000);
      // x holds i at 1 Hz from 20 s before start, so its sample at start holds 20.
      const xStart = start.sub(TimeSpan.seconds(20));
      await synnax.write(xStart, {
        [xKeys.time]: Array.from({ length: 30 }, (_, i) =>
          xStart.add(TimeSpan.seconds(i)),
        ),
        [xKeys.data]: Array.from({ length: 30 }, (_, i) => i),
      });
      // y holds j every 100 ms from half a second after start.
      const yStart = start.add(TimeSpan.milliseconds(500));
      await synnax.write(yStart, {
        [yKeys.time]: Array.from({ length: 95 }, (_, j) =>
          yStart.add(TimeSpan.milliseconds(100 * j)),
        ),
        [yKeys.data]: Array.from({ length: 95 }, (_, j) => j),
      });
      const window = staticWindow(
        new TimeRange(yStart, start.add(TimeSpan.seconds(10))),
      );
      const { gl } = canvasTest.createGL();
      const recorder = canvasTest.record();
      (recorder as { gl: unknown }).gl = gl;
      const props: line.LineProps = {
        region: box.construct(0, 0, 800, 600),
        dataToDecimalScale: new scale.XY(
          scale.Transform.scale<number>(20, 30).scale(0, 1),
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
                channel: xKeys.data,
                xChannel: xKeys.data,
                window,
              }),
              y: telem.channelData({
                channel: yKeys.data,
                xChannel: xKeys.data,
                window,
              }),
              color: color.construct("#ff0000"),
            },
          },
        },
      });
      const plotted = h.child<line.Line>("line");
      // The five y samples before x's first sample in the window hold x's sample at
      // start.
      await vi.waitFor(
        () => {
          plotted.render(props);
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
