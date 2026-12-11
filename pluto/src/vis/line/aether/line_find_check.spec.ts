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
import { describe, expect, it } from "vitest";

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

const sourceSpec = (source: telemTest.TestSource<Data>): telem.SeriesSourceSpec => ({
  type: telemTest.TestSource.TYPE,
  props: { testId: source.id },
  variant: "source",
  valueType: "series",
});

// Returns a source of the values on the clock, stamped at the seconds.
const source = (data: number[], seconds: number[], clock: number) => {
  const s = new Series({
    data: new Float32Array(data),
    dataType: DataType.FLOAT32,
    timeRange: RANGE,
    clock,
  });
  const src = telemTest.source<Data>([s.bounds, new MultiSeries([s])]);
  src.time = new MultiSeries([
    new Series({
      data: new BigInt64Array(seconds.map((t) => TimeStamp.seconds(t).valueOf())),
      dataType: DataType.TIMESTAMP,
      timeRange: RANGE,
      clock,
    }),
  ]);
  return src;
};

// Returns a source of an index on the clock: its values are its stamps in seconds.
const index = (seconds: number[], clock: number) => {
  const time = new MultiSeries([
    new Series({
      data: new BigInt64Array(seconds.map((t) => TimeStamp.seconds(t).valueOf())),
      dataType: DataType.TIMESTAMP,
      timeRange: RANGE,
      clock,
    }),
  ]);
  const src = telemTest.source<Data>([time.bounds, time]);
  src.time = time;
  src.stamps = true;
  return src;
};

// Mounts a line of x against y, each a source of values and their stamps in seconds,
// and returns the value found at the x target.
const find = (
  x: [number[], number[], number],
  y: [number[], number[], number],
  target: number,
): { x: number; y: number } => findIn(source(...x), source(...y), target);

// Mounts a line of the x source against the y source, and returns the value found at
// the x target.
const findIn = (
  x: telemTest.TestSource<Data>,
  y: telemTest.TestSource<Data>,
  target: number,
): { x: number; y: number } => {
  const recorder = canvasTest.record();
  (recorder as { gl: unknown }).gl = canvasTest.createGL().gl;
  recorder.resize(PROPS.region, 1);
  const h = renderAether(lineTest.Host, {
    state: {},
    render: recorder,
    registry: { [line.Line.TYPE]: line.Line },
    children: {
      line: {
        type: line.Line.TYPE,
        state: {
          x: sourceSpec(x),
          y: sourceSpec(y),
          color: color.construct("#ff0000"),
        },
      },
    },
  });
  const l = h.child<line.Line>("line");
  lineTest.frame(l, PROPS);
  return l.findByXValue(PROPS, target).value;
};

describe("Line on two clocks", () => {
  describe("findByXValue", () => {
    it("should find a point after a gap past the hold limit of x", () => {
      // y at 6.5 s lies past the hold limit of x, so its held x is NaN.
      expect(
        find(
          [[10, 20, 30, 80, 90], [1, 2, 3, 8, 9], 1],
          [[1, 2, 3, 4, 5], [3, 5, 6.5, 8, 9], 2],
          80,
        ),
      ).toEqual({ x: 80, y: 4 });
    });

    it("should find a point after y samples before the first sample of x", () => {
      expect(find([[20], [2], 1], [[1, 2, 3], [1, 2, 3], 2], 20)).toEqual({
        x: 20,
        y: 2,
      });
    });

    it("should find a point after a gap past the hold limit of an index x", () => {
      const s = (t: number) => Number(TimeStamp.seconds(t).valueOf());
      expect(
        findIn(
          index([1, 2, 3, 8, 9], 1),
          source([1, 2, 3, 4, 5], [3, 5, 6.5, 8, 9], 2),
          s(8),
        ),
      ).toEqual({ x: s(8), y: 4 });
    });

    it("should find a point after y samples before an index x starts", () => {
      const s = (t: number) => Number(TimeStamp.seconds(t).valueOf());
      expect(findIn(index([2], 1), source([1, 2, 3], [1, 2, 3], 2), s(2))).toEqual({
        x: s(2),
        y: 2,
      });
    });

    it("should find the same points on one clock", () => {
      expect(
        find([[30, 30, 80, 90], [3, 5, 8, 9], 1], [[1, 2, 4, 5], [3, 5, 8, 9], 1], 80),
      ).toEqual({ x: 80, y: 4 });
    });
  });
});
