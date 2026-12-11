// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type bounds,
  box,
  color,
  DataType,
  MultiSeries,
  scale,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(100));

const PROPS: line.LineProps = {
  region: box.construct(0, 0, 800, 600),
  dataToDecimalScale: scale.XY.IDENTITY,
};

type Data = [bounds.Bounds, MultiSeries];

const values = (data: number[], clock: number): Series =>
  new Series({
    data: new Float32Array(data),
    dataType: DataType.FLOAT32,
    timeRange: RANGE,
    clock,
  });

const stamps = (seconds: number[], clock: number): Series =>
  new Series({
    data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
    dataType: DataType.TIMESTAMP,
    timeRange: RANGE,
    clock,
  });

// The samples of one series: their values and the second of each.
type Samples = [number[], number[]];

// A read of a channel: its data and the time of its samples, each a new series.
interface Read {
  data: Data;
  time: MultiSeries;
}

const read = (clock: number, ...series: Samples[]): Read => {
  const data = new MultiSeries(series.map(([v]) => values(v, clock)));
  return {
    data: [data.bounds, data],
    time: new MultiSeries(series.map(([, s]) => stamps(s, clock))),
  };
};

const lookBack = (data: number[], seconds: number[], end: number): telem.LookBack => ({
  data: new MultiSeries([values(data, 1)]),
  time: new MultiSeries([stamps(seconds, 1)]),
  end: TimeStamp.seconds(end),
});

const sourceSpec = (source: telemTest.TestSource<Data>): telem.SeriesSourceSpec => ({
  type: telemTest.TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "series",
});

// x on clock 1 has 10, 20, and 30 at seconds 2, 3, and 4.
const X: Samples = [
  [10, 20, 30],
  [2, 3, 4],
];

// y on clock 2 has two samples before x's first sample, and two after it.
const Y: Samples = [
  [1, 2, 3, 4],
  [1.2, 1.7, 2.5, 3.5],
];

// Mounts a line of x and y. Each source serves one draw to every read, as ChannelData
// serves an XY line, and x serves back when a read asks for its look-back.
const mount = (x: Read, y: Read, back?: telem.LookBack) => {
  const { gl } = canvasTest.createGL();
  const xSource = telemTest.source<Data>(x.data);
  xSource.time = x.time;
  xSource.lookBack = back;
  const ySource = telemTest.source<Data>(y.data);
  ySource.time = y.time;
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
        },
      },
    },
  });
  const l = h.child<line.Line>("line");
  // Draws a frame, then returns the x bounds of the next frame.
  const bounds = (): bounds.Bounds => {
    lineTest.frame(l, PROPS);
    return l.xBounds().bounds;
  };
  // Serves new data for x, with new series.
  const setX = (next: Read): void => {
    xSource.time = next.time;
    xSource.setValue(next.data);
  };
  return { line: l, xSource, bounds, setX };
};

describe("Line x bounds over x's look-back", () => {
  it("should widen x's bounds below and above to the look-back values that y holds", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, 40], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 5, upper: 40 });
  });

  it("should widen only the upper bound of x to a look-back value above it", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([50, 60], [0.5, 1], 2));
    expect(m.bounds()).toEqual({ lower: 10, upper: 60 });
  });

  it("should keep x's bounds for a y with no sample before x's first sample", () => {
    const y = read(2, [
      [3, 4],
      [2.5, 3.5],
    ]);
    const m = mount(read(1, X), y, lookBack([5, 40], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 10, upper: 30 });
  });

  it("should widen x's bounds by each y series that holds a look-back value", () => {
    const y = read(
      2,
      [[1], [1.2]],
      [
        [2, 3],
        [1.7, 2.5],
      ],
      [[], []],
    );
    const m = mount(read(1, X), y, lookBack([5, 40], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 5, upper: 40 });
  });

  it("should skip a NaN look-back value that y holds", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, NaN], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 5, upper: 30 });
  });

  it("should leave an infinite sample of x out of x's bounds", () => {
    const m = mount(
      read(1, [
        [10, 20, Infinity],
        [2, 3, 4],
      ]),
      read(2, Y),
      lookBack([7, 8], [0.5, 1], 2),
    );
    expect(m.bounds()).toEqual({ lower: 8, upper: 20 });
  });

  it.each([
    ["above", [5, Infinity], { lower: 5, upper: 30 }],
    ["below", [-Infinity, 40], { lower: 10, upper: 40 }],
  ])(
    "should leave an infinite look-back value %s x out of x's bounds, as x's own",
    (_, back, want) => {
      const m = mount(read(1, X), read(2, Y), lookBack(back, [1, 1.5], 2));
      expect(m.bounds()).toEqual(want);
    },
  );

  it("should keep x's bounds when y holds only NaN look-back values", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([7, NaN], [0.5, 1], 2));
    expect(m.bounds()).toEqual({ lower: 10, upper: 30 });
  });

  it(
    "should narrow x's bounds when x gets an earlier first sample and the look-back " +
      "is not read again yet",
    () => {
      const m = mount(read(1, X), read(2, Y), lookBack([50, 60], [0.5, 1], 2));
      expect(m.bounds()).toEqual({ lower: 10, upper: 60 });
      m.setX(
        read(1, [
          [5, 10, 20, 30],
          [1.1, 2, 3, 4],
        ]),
      );
      expect(m.bounds()).toEqual({ lower: 5, upper: 30 });
    },
  );

  it(
    "should keep the look-back value that y holds when x's first sample moves later " +
      "and the look-back is not read again yet",
    () => {
      const m = mount(read(1, X), read(2, Y), lookBack([50, 60], [0.5, 1], 2));
      expect(m.bounds()).toEqual({ lower: 10, upper: 60 });
      m.setX(
        read(1, [
          [20, 30],
          [3, 4],
        ]),
      );
      expect(m.bounds()).toEqual({ lower: 20, upper: 60 });
    },
  );

  it("should widen x's bounds to a new look-back value that y holds", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([50, 60], [0.5, 1], 2));
    expect(m.bounds()).toEqual({ lower: 10, upper: 60 });
    m.xSource.lookBack = lookBack([50, 70], [0.5, 1.6], 2);
    expect(m.bounds()).toEqual({ lower: 10, upper: 70 });
  });

  it("should widen x's bounds when y grows by a sample before x's first sample", () => {
    const grown = (dataType: DataType): Series =>
      Series.alloc({
        capacity: 8,
        dataType,
        timeRange: new TimeRange(RANGE),
        clock: 2,
      });
    const yValues = grown(DataType.FLOAT32);
    const yTimes = grown(DataType.TIMESTAMP);
    const push = (value: number, second: number): void => {
      yValues.write(values([value], 2));
      yTimes.write(stamps([second], 2));
    };
    push(1, 1.2);
    const y = new MultiSeries([yValues]);
    const m = mount(
      read(1, X),
      { data: [y.bounds, y], time: new MultiSeries([yTimes]) },
      lookBack([50, 60], [0.5, 1.6], 2),
    );
    expect(m.bounds()).toEqual({ lower: 10, upper: 50 });
    push(2, 1.7);
    expect(m.bounds()).toEqual({ lower: 10, upper: 60 });
  });

  it("should give x's bounds and ask x for no look-back on one clock", () => {
    const x = read(1, X);
    const m = mount(
      x,
      read(1, [
        [1, 2, 3],
        [2, 3, 4],
      ]),
      lookBack([50, 60], [0.5, 1], 2),
    );
    const value = vi.spyOn(m.xSource, "value");
    expect(m.bounds()).toEqual({ lower: 10, upper: 30 });
    expect(m.line.xBounds().bounds).toEqual(x.data[0]);
    expect(value.mock.calls.map(([props]) => props?.lookBack)).toEqual(
      value.mock.calls.map(() => undefined),
    );
    value.mockRestore();
  });
});
