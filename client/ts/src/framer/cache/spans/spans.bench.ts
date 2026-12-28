// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, dynamicWindow, Series, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { test } from "vitest";

import { spans as cacheSpans } from "@/framer/cache/spans";

// A page of sparklines on 1 kHz channels, whose stream sends a frame each 50 ms.
const LINES = 100;
const WINDOW = TimeSpan.minutes(2);
const PERIOD = TimeSpan.milliseconds(1);
const SAMPLES = 50;
const START = TimeStamp.seconds(1_750_000_000);

const createFrame = (n: number, length: number): cacheSpans.Timed => {
  const stamps = new BigInt64Array(length);
  const values = new Float32Array(length);
  for (let i = 0; i < length; i++) {
    stamps[i] = START.add(PERIOD.mult(n + i)).valueOf();
    values[i] = Math.sin((n + i) / 1000);
  }
  return {
    series: new Series({ data: values }),
    time: new Series({ data: stamps, dataType: DataType.TIMESTAMP }),
  };
};

// Opens the average and the band of each line. run folds the frame that prepare builds,
// and reads the points to draw when drawn.
const openLines = (drawn: boolean) => {
  const length = Number(WINDOW.valueOf() / PERIOD.valueOf());
  let frame = createFrame(0, length);
  let next = length;
  const spans = Array.from({ length: LINES }, () =>
    (["average", "min_max"] as const).map(
      (aggregation) =>
        new cacheSpans.Spans({
          window: dynamicWindow(WINDOW),
          count: aggregation === "average" ? 128 : 256,
          aggregation,
        }),
    ),
  ).flat();
  spans.forEach((s) => s.add(frame));
  const prepare = (): void => {
    frame = createFrame(next, SAMPLES);
    next += SAMPLES;
  };
  const run = (): void => {
    for (const s of spans) {
      s.add(frame);
      if (drawn) s.points();
    }
  };
  return { prepare, run };
};

test("stream", async ({ bench }) => {
  const [hidden, drawn] = [openLines(false), openLines(true)];
  await bench.compare(
    bench(
      `${LINES} lines, ${SAMPLES} samples`,
      { beforeEach: hidden.prepare },
      hidden.run,
    ),
    bench(
      `${LINES} lines, ${SAMPLES} samples, read to draw`,
      { beforeEach: drawn.prepare },
      drawn.run,
    ),
  );
});
