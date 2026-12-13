// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";
import path from "node:path";

import { DataType, MultiSeries, Series, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { telem } from "@/telem/aether";
import { pair } from "@/vis/line/aether/pair";

// The hold vectors are shared with arc/go/join, which holds a calculation's inputs by
// the same rule.
const VECTORS = path.resolve(
  import.meta.dirname,
  "../../../../../../x/testdata/hold/vectors.json",
);

interface Samples {
  values: number[];
  seconds: number[];
}

interface Vector {
  name: string;
  x: Samples;
  // The samples of x before its first sample, which only fill its hold limit and held
  // sample.
  back?: Samples;
  y: number[];
  // The value of x that each stamp of y holds, or null for no point.
  held: (number | null)[];
}

const vectors = JSON.parse(readFileSync(VECTORS, "utf-8")) as { cases: Vector[] };

const X_CLOCK = 1;
const Y_CLOCK = 2;
const RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(10_000));

const onClock = (data: number[], clock: number): MultiSeries =>
  new MultiSeries([
    new Series({
      data: new Float64Array(data),
      dataType: DataType.FLOAT64,
      timeRange: RANGE,
      clock,
    }),
  ]);

const stamps = (seconds: number[], clock: number): MultiSeries =>
  new MultiSeries([
    new Series({
      data: new BigInt64Array(seconds.map((s) => TimeStamp.seconds(s).valueOf())),
      dataType: DataType.TIMESTAMP,
      timeRange: RANGE,
      clock,
    }),
  ]);

// Returns the look-back of x's samples before its first sample, which ends there.
const lookBack = ({ back, x }: Vector): telem.LookBack | undefined =>
  back == null
    ? undefined
    : {
        data: onClock(back.values, X_CLOCK),
        time: stamps(back.seconds, X_CLOCK),
        end: TimeStamp.seconds(x.seconds[0]),
      };

describe("hold vectors", () => {
  it.each(vectors.cases.map((v) => [v.name, v] as const))("should %s", (_, v) => {
    const out = new pair.Hold().x(
      onClock(v.x.values, X_CLOCK),
      stamps(v.x.seconds, X_CLOCK),
      onClock(
        v.y.map(() => 0),
        Y_CLOCK,
      ),
      stamps(v.y, Y_CLOCK),
      lookBack(v),
    );
    const held = out.series
      .toSorted((a, b) => Number(a.alignment - b.alignment))
      .flatMap((s) =>
        Array.from({ length: s.length }, (_, i) => Number(s.at(i, true))),
      );
    expect(held.map((h) => (Number.isNaN(h) ? null : h))).toEqual(v.held);
  });
});
