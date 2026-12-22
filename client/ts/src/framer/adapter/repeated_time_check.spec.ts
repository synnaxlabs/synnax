// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { ReadAdapter } from "@/framer/adapter";
import { Frame } from "@/index";

const TIME = new channel.Channel({
  key: 1,
  name: "time",
  dataType: DataType.TIMESTAMP,
  isIndex: true,
}).payload;
const DATA = new channel.Channel({
  key: 2,
  name: "temperature",
  dataType: DataType.FLOAT64,
  index: 1,
}).payload;
const CALC = new channel.Channel({
  key: 3,
  name: "temp_f",
  dataType: DataType.FLOAT64,
  virtual: true,
  calculated: true,
}).payload;

const values = (...data: number[]): Series =>
  new Series({ data: new Float64Array(data), alignment: 0n, clock: TIME.key });
const stamps = (...data: bigint[]): Series =>
  new Series({
    data: new BigInt64Array(data),
    dataType: DataType.TIMESTAMP,
    alignment: 0n,
    clock: TIME.key,
  });

const open = async (...channels: channel.Payload[]): Promise<ReadAdapter> =>
  await ReadAdapter.open(
    async () => channels,
    channels.map(({ key }) => key),
  );

describe("Check: the time column of a read beside a calculation", () => {
  it("should hold each stamp of a stream once and still time the calculation", async () => {
    const adapter = await open(TIME, DATA, CALC);
    // The writer's frame, then the calculation's frame with the time of its output.
    const written = adapter.adapt(
      new Frame([TIME.key, DATA.key], [stamps(5n, 6n), values(1, 2)]),
      true,
    );
    const calculated = adapter.adapt(
      new Frame([CALC.key, TIME.key], [values(33, 35), stamps(5n, 6n)]),
      true,
    );
    expect(Array.from(calculated.time(CALC.key))).toEqual([5n, 6n]);
    const column = [written, calculated].flatMap((f) => Array.from(f.get(TIME.key)));
    expect(column).toEqual([5n, 6n]);
  });

  it("should hold the stamps of a streamed frame with no data", async () => {
    const adapter = await open(TIME, DATA, CALC);
    const frame = adapter.adapt(new Frame([TIME.key], [stamps(5n, 6n)]), true);
    expect(Array.from(frame.get(TIME.key))).toEqual([5n, 6n]);
  });

  it("should hold the stamps of a history read of the index and the calculation", async () => {
    const adapter = await open(TIME, CALC);
    const frame = adapter.adapt(
      new Frame([CALC.key, TIME.key], [values(33, 35), stamps(5n, 6n)]),
      false,
    );
    expect(Array.from(frame.get(TIME.key))).toEqual([5n, 6n]);
    expect(Array.from(frame.time(CALC.key))).toEqual([5n, 6n]);
  });
});
