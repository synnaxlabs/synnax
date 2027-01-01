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
  DataType,
  MultiSeries,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import type { line } from "@/vis/line/aether";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const { PROPS, RANGE, values, stamps } = lineTest;
type Data = lineTest.Data;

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
  const { line: l, update } = lineTest.mount(xSource, ySource, gl);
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
  return { line: l, xSource, ySource, bounds, setX, update };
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

// The x value that each op of layout draws at each of its samples.
const drawnX = ({ ops }: line.Layout): number[][] =>
  ops.map((op) =>
    Array.from({ length: op.count }, (_, i) => Number(op.x.at(op.xOffset + i, true))),
  );

describe("Line look-back from the last frame that drew", () => {
  // y's two samples before x's first sample hold the look-back.
  const HELD = [[5, 40, 10, 20]];

  // Draws the line until it draws x's look-back, runs between on other data, then
  // returns what the line draws once y serves its first data again.
  const drawAfter = (between: (m: ReturnType<typeof mount>) => void): number[][] => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, 40], [1, 1.5], 2));
    lineTest.frame(m.line, PROPS);
    expect(drawnX(lineTest.frame(m.line, PROPS))).toEqual(HELD);
    const { time } = m.ySource;
    const { data } = m.ySource.value();
    between(m);
    m.ySource.time = time;
    m.ySource.setValue(data);
    return drawnX(lineTest.frame(m.line, PROPS));
  };

  it("should draw x's look-back after x and y bounds read y with no time", () => {
    const drawn = drawAfter((m) => {
      m.ySource.time = undefined;
      m.line.xBounds();
      m.line.yBounds({ lower: 0, upper: 100 });
    });
    expect(drawn).toEqual(HELD);
  });

  it("should draw x's look-back after y bounds read y on the clock of x", () => {
    const drawn = drawAfter((m) => {
      const onX = read(1, Y);
      m.ySource.time = onX.time;
      m.ySource.setValue(onX.data);
      m.line.yBounds({ lower: 0, upper: 100 });
    });
    expect(drawn).toEqual(HELD);
  });

  it("should draw x's look-back after a layout of y with no time that does not draw", () => {
    const drawn = drawAfter((m) => {
      m.ySource.time = undefined;
      m.line.layout({ ...PROPS, canvases: ["gl"], pointer: null });
    });
    expect(drawn).toEqual(HELD);
  });

  it("should draw x's look-back after a frame that draws y with no time", () => {
    const drawn = drawAfter((m) => {
      m.ySource.time = undefined;
      lineTest.frame(m.line, PROPS);
    });
    expect(drawn).toEqual(HELD);
  });

  it("should draw x's look-back in the first frame that knows y's time", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, 40], [1, 1.5], 2));
    const { time } = m.ySource;
    m.ySource.time = undefined;
    lineTest.frame(m.line, PROPS);
    lineTest.frame(m.line, PROPS);
    m.ySource.time = time;
    expect(drawnX(lineTest.frame(m.line, PROPS))).toEqual(HELD);
  });

  it("should draw x's look-back after y's source takes a new spec in place", () => {
    const drawn = drawAfter((m) => {
      const y = telemTest.seriesSourceSpec(m.ySource);
      m.update({ y: { ...y, props: { ...y.props, window: 1 } } });
    });
    expect(drawn).toEqual(HELD);
  });

  it("should widen x's bounds after y bounds read y with no time", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, 40], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 5, upper: 40 });
    const { time } = m.ySource;
    m.ySource.time = undefined;
    m.line.yBounds({ lower: 0, upper: 100 });
    m.ySource.time = time;
    expect(m.line.xBounds().bounds).toEqual({ lower: 5, upper: 40 });
  });

  it("should give x's own bounds while y's time is unknown", () => {
    const m = mount(read(1, X), read(2, Y), lookBack([5, 40], [1, 1.5], 2));
    expect(m.bounds()).toEqual({ lower: 5, upper: 40 });
    m.ySource.time = undefined;
    expect(m.bounds()).toEqual({ lower: 10, upper: 30 });
  });
});
