// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DataType,
  MultiSeries,
  Series,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { line } from "@/vis/line/aether";
import { reduce } from "@/vis/line/aether/reduce";
import { render } from "@/vis/render";

const CLOCK = 1;
const THRESHOLD = TimeSpan.milliseconds(2);

// A series on one clock whose sample i has the value i + first, and whose time range
// gives each sample one second.
const series = (first: number, length: number, f: (i: number) => number): Series =>
  new Series({
    data: new Float32Array(Array.from({ length }, (_, i) => f(i + first))),
    dataType: DataType.FLOAT32,
    alignment: BigInt(first),
    timeRange: new TimeRange(
      TimeStamp.seconds(first),
      TimeStamp.seconds(first + length),
    ),
    clock: CLOCK,
  });

// A long series that a pan cuts at its end, and the series that continues it.
const A = 10_001;
const B = 100;
const xs = new MultiSeries([series(0, A, (i) => i), series(A, B, (i) => i)]);
const ys = new MultiSeries([
  series(0, A, (i) => (i * 7) % 13),
  series(A, B, (i) => (i * 7) % 13),
]);

const GROUP = 2;

// Draws the line as Line.layout does for a sorted x: build, cut to the view, reduce.
const draw = (r: reduce.Reducer, view: { lower: number; upper: number }) =>
  r.reduce(
    reduce.inView(line.buildDrawOperations(xs, ys, THRESHOLD), view, GROUP),
    "min_max",
    GROUP,
  );

const shape = (ops: line.DrawOperation[]): number[] => ops.map((op) => op.count);

describe("Reducer on one clock", () => {
  it("should draw the same ops as a new reducer after a pan away and back", () => {
    // Two views of one span, so the group size does not change across the pan.
    const home = { lower: 0, upper: 10_050 };
    const left = { lower: -5_050, upper: 5_000 };
    const r = new reduce.Reducer(new render.GLData());
    const first = shape(draw(r, home));
    draw(r, left);
    const back = shape(draw(r, home));
    const fresh = shape(draw(new reduce.Reducer(new render.GLData()), home));
    expect(first).toEqual(fresh);
    expect(back).toEqual(fresh);
  });
});
