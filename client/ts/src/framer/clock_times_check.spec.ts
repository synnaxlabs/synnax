// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.
import { DataType, MultiSeries, Series } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { framer } from "@/framer";
import { addTime } from "@/framer/testutil";

const CLOCK = 7;

// The search that ClockTimes replaced: it tries each time series for each piece.
const stampsOf = (times: Series[], series: Series): Series | null => {
  const step = series.alignmentMultiple;
  const pieces: Series[] = [];
  let at = series.alignment;
  let left = series.length;
  do {
    let held: Series | null = null;
    let from = 0;
    let taken = -1;
    for (const time of times) {
      const start = at - time.alignment;
      if (time.alignmentMultiple !== step || start < 0n || start % step !== 0n)
        continue;
      const offset = Number(start / step);
      const count = Math.min(left, time.length - offset);
      if (count <= taken) continue;
      [held, from, taken] = [time, offset, count];
      if (taken === left) break;
    }
    if (held == null || (taken === 0 && left > 0)) return null;
    pieces.push(held.sub(from, from + taken));
    at += BigInt(taken) * step;
    left -= taken;
  } while (left > 0);
  if (pieces.length === 1) return pieces[0];
  const { data, dataType, timeRange } = new MultiSeries(pieces);
  return new Series({
    data,
    dataType,
    timeRange,
    alignment: series.alignment,
    alignmentMultiple: step,
    clock: series.clock,
  });
};

// A generator of the same numbers on each run of a case.
const numbers =
  (state: number) =>
  (max: number): number => {
    state = (Math.imul(state, 1103515245) + 12345) & 0x7fffffff;
    return Math.floor((state / 0x7fffffff) * max) % max;
  };

// Each stamp follows from its alignment, and four samples in a line share one stamp, so
// time series that overlap agree, and the edge of one can repeat the stamp before it.
const timeAt = (start: number, length: number, multiple: number): Series =>
  new Series({
    data: BigInt64Array.from({ length }, (_, i) =>
      BigInt(Math.floor((start + i * multiple) / 4) * 10),
    ),
    dataType: DataType.TIMESTAMP,
    alignment: BigInt(start),
    alignmentMultiple: BigInt(multiple),
    clock: CLOCK,
  });

const dataAt = (start: number, length: number, multiple: number): Series =>
  new Series({
    data: new Float32Array(length),
    alignment: BigInt(start),
    alignmentMultiple: BigInt(multiple),
    clock: CLOCK,
  });

describe("Check: the times of a frame", () => {
  it("should give what a search of each time series gives", () => {
    let found = 0;
    let missing = 0;
    for (let n = 1; n <= 4000; n++) {
      const next = numbers(n);
      const multiples = next(3) === 0 ? [1, 2, 3] : [1];
      const times = Array.from({ length: 1 + next(8) }, () =>
        timeAt(next(40), next(12), multiples[next(multiples.length)]),
      );
      const frame = new framer.Frame();
      const cut = next(times.length + 1);
      times.slice(0, cut).forEach((t) => addTime(frame, t));
      for (let i = 0; i < 6; i++) {
        // A search between two adds must not hide the later one.
        if (i === 2) times.slice(cut).forEach((t) => addTime(frame, t));
        const held = i < 2 ? times.slice(0, cut) : times;
        const data = dataAt(next(44), next(16), multiples[next(multiples.length)]);
        const want = stampsOf(held, data);
        if (want == null) {
          missing++;
          expect(() => frame.time(data), `case ${n}`).toThrow("holds no time");
          continue;
        }
        found++;
        const got = frame.time(data);
        expect(Array.from(got.data), `case ${n}`).toEqual(Array.from(want.data));
        expect(got.alignment, `case ${n}`).toBe(want.alignment);
        expect(got.alignmentMultiple, `case ${n}`).toBe(want.alignmentMultiple);
      }
    }
    expect(found).toBeGreaterThan(2000);
    expect(missing).toBeGreaterThan(2000);
  });

  it("should give the time of the first of two time series at one alignment", () => {
    const frame = new framer.Frame();
    const at = (stamp: bigint): Series =>
      new Series({
        data: BigInt64Array.from([stamp, stamp + 1n]),
        dataType: DataType.TIMESTAMP,
        alignment: 5n,
        clock: CLOCK,
      });
    addTime(frame, at(100n));
    addTime(frame, at(200n));
    expect(frame.time(dataAt(5, 2, 1)).data).toEqual(BigInt64Array.from([100n, 101n]));
  });
});
