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
  DataType,
  MultiSeries,
  scale,
  Series,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { type telem } from "@/telem/aether";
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

// A read of a channel: its data and the time of its samples, each a new series.
interface Read {
  data: Data;
  time: MultiSeries;
}

const read = (data: number[], seconds: number[], clock: number): Read => {
  const s = values(data, clock);
  return {
    data: [s.bounds, new MultiSeries([s])],
    time: new MultiSeries([stamps(seconds, clock)]),
  };
};

const sourceSpec = (source: telemTest.TestSource<Data>): telem.SeriesSourceSpec => ({
  type: telemTest.TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "series",
});

// Mounts a line whose x is on clock 1 and whose y is on clock 2. The y source serves
// the read of bounds (extremesKept) from boundsY, and every other read from drawY, as
// ChannelData serves them from two subscriptions.
const mount = (drawY: Read, boundsY: Read) => {
  const { gl, calls } = canvasTest.createGL();
  const x = read([10, 20, 30], [1, 2, 3], 1);
  const xSource = telemTest.source<Data>(x.data);
  xSource.time = x.time;
  const ySource = telemTest.source<Data>(drawY.data);
  vi.spyOn(ySource, "value").mockImplementation((props?: telem.ValueProps) => {
    const r = props?.extremesKept === true ? boundsY : drawY;
    return { data: r.data, status: ySource.status, time: r.time };
  });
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
  return { line: h.child<line.Line>("line"), calls };
};

const BUFFER_OPS = new Set(["createBuffer", "bufferData", "deleteBuffer"]);

// Returns the buffer calls of a render that follows a render and a read of y bounds,
// with no new samples between them.
const buffersOfSecondRender = (drawY: Read, boundsY: Read): string[] => {
  const m = mount(drawY, boundsY);
  m.line.render(PROPS);
  m.line.yBounds({ lower: 0, upper: 100 });
  const from = m.calls.length;
  m.line.render(PROPS);
  return m.calls
    .slice(from)
    .map((c) => c.op)
    .filter((op) => BUFFER_OPS.has(op));
};

describe("Line on two clocks", () => {
  const Y = [1, 2, 3, 4];
  const Y_SECONDS = [1, 1.5, 2, 2.5];

  it("should make no buffer calls at a render with no new samples", () => {
    const y = read(Y, Y_SECONDS, 2);
    expect(buffersOfSecondRender(y, y)).toEqual([]);
  });

  it(
    "should make no buffer calls at a render with no new samples when the y axis " +
      "reads its bounds from other series",
    () => {
      expect(
        buffersOfSecondRender(read(Y, Y_SECONDS, 2), read(Y, Y_SECONDS, 2)),
      ).toEqual([]);
    },
  );
});
