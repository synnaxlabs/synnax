// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { MultiSeries, Series } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { lineTest } from "@/vis/line/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const { PROPS, values, stamps } = lineTest;
type Data = lineTest.Data;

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

// Mounts a line whose x is on clock 1 and whose y is on clock 2. Each source serves
// one draw to every read, as ChannelData serves an XY line.
const mount = (y: Read) => {
  const { gl, calls } = canvasTest.createGL();
  const x = read([10, 20, 30], [1, 2, 3], 1);
  const xSource = telemTest.source<Data>(x.data);
  xSource.time = x.time;
  const ySource = telemTest.source<Data>(y.data);
  ySource.time = y.time;
  return { line: lineTest.mount(xSource, ySource, gl).line, calls };
};

const BUFFER_OPS = new Set(["createBuffer", "bufferData", "deleteBuffer"]);

describe("Line on two clocks", () => {
  const Y = [1, 2, 3, 4];
  const Y_SECONDS = [1, 1.5, 2, 2.5];

  it(
    "should make no buffer calls and build no held series at a render with no new " +
      "samples after a read of y bounds and a find",
    () => {
      const m = mount(read(Y, Y_SECONDS, 2));
      lineTest.frame(m.line, PROPS);
      const from = m.calls.length;
      const alloc = vi.spyOn(Series, "alloc");
      m.line.yBounds({ lower: 0, upper: 100 });
      m.line.findByXValue(PROPS, 20);
      lineTest.frame(m.line, PROPS);
      expect(alloc).not.toHaveBeenCalled();
      alloc.mockRestore();
      expect(
        m.calls
          .slice(from)
          .map((c) => c.op)
          .filter((op) => BUFFER_OPS.has(op)),
      ).toEqual([]);
    },
  );
});
