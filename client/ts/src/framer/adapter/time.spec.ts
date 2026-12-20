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
import { type ChannelRetriever, ReadAdapter } from "@/framer/adapter";
import { Frame, NotFoundError } from "@/index";

const INDEX = new channel.Channel({
  key: 1,
  name: "a_time",
  dataType: DataType.TIMESTAMP,
  isIndex: true,
}).payload;
const DATA = new channel.Channel({
  key: 3,
  name: "d",
  dataType: DataType.FLOAT64,
  index: 1,
}).payload;
const CALC = new channel.Channel({
  key: 4,
  name: "calc",
  dataType: DataType.FLOAT64,
  virtual: true,
  calculated: true,
}).payload;

const retrieveChannels: ChannelRetriever = async (params) => {
  const wanted = (Array.isArray(params) ? params : [params]) as Array<
    channel.Key | channel.Name
  >;
  return [INDEX, DATA, CALC].filter(
    (ch) => wanted.includes(ch.key) || wanted.includes(ch.name),
  );
};

const stamps = (values: bigint[], alignment: bigint, clock: number): Series =>
  new Series({
    data: new BigInt64Array(values),
    dataType: DataType.TIMESTAMP,
    alignment,
    clock,
  });

const values = (data: number[], alignment: bigint, clock: number): Series =>
  new Series({ data: new Float64Array(data), alignment, clock });

// read adapts frame as a read of keys.
const read = async (keys: channel.Key[] | channel.Name[], frame: Frame) =>
  (await ReadAdapter.open(retrieveChannels, keys)).adapt(frame);

describe("Frame.time across copies", () => {
  // timed returns a read of channel 3 whose time is on clock 1.
  const timed = async (): Promise<Frame> =>
    await read(
      [3],
      new Frame([3, 1], [values([1, 2], 0n, 1), stamps([5n, 6n], 0n, 1)]),
    );
  const times = (fr: Frame): bigint[] => Array.from(fr.time(3)) as bigint[];

  it("should keep the time of a frame that it pushes", async () => {
    const fr = new Frame();
    fr.push(await timed());
    expect(times(fr)).toEqual([5n, 6n]);
  });

  it("should keep the time in concat, filter, map, mapFilter, and get", async () => {
    const fr = await timed();
    expect(times(new Frame().concat(fr))).toEqual([5n, 6n]);
    expect(times(fr.filter(() => true))).toEqual([5n, 6n]);
    expect(times(fr.map((k, s) => [k, s]))).toEqual([5n, 6n]);
    expect(times(fr.mapFilter((k, s) => [k, s, true]))).toEqual([5n, 6n]);
    expect(times(fr.get([3]))).toEqual([5n, 6n]);
  });

  it("should keep the time of a frame that it copies", async () => {
    expect(times(new Frame(await timed()))).toEqual([5n, 6n]);
  });
});

describe("Frame.time", () => {
  it("should keep the time of each frame that a frame pushes or joins", async () => {
    const first = await read(
      [3],
      new Frame([3, 1], [values([1, 2], 0n, 1), stamps([5n, 6n], 0n, 1)]),
    );
    const second = await read(
      [3],
      new Frame([3, 1], [values([3], 2n, 1), stamps([7n], 2n, 1)]),
    );
    const pushed = new Frame();
    pushed.push(first);
    pushed.push(second);
    expect(Array.from(pushed.time(3))).toEqual([5n, 6n, 7n]);
    expect(Array.from(first.concat(second).time(3))).toEqual([5n, 6n, 7n]);
  });

  it("should time samples that went ahead with the stamps of a later frame", async () => {
    // The Core streams samples that go ahead of their clock with no stamps, and owes
    // the stamps to a later frame that can hold no series of a requested channel.
    const ahead = await read([3], new Frame([3], [values([1, 2], 0n, 1)]));
    const owed = await read([3], new Frame([1], [stamps([5n, 6n], 0n, 1)]));
    const pushed = new Frame();
    pushed.push(ahead);
    pushed.push(owed);
    expect(Array.from(pushed.time(3))).toEqual([5n, 6n]);
  });

  it("should drop the stamps of a clock that no requested channel uses", async () => {
    const fr = await read([3], new Frame([2], [stamps([5n, 6n], 0n, 2)]));
    expect(fr.series).toHaveLength(0);
    expect(() => fr.time(values([1, 2], 0n, 2))).toThrow(NotFoundError);
  });

  it("should give each series of a channel on two clocks its own time", async () => {
    // A read across a change of index holds series of the channel on its old clock.
    const fr = await read(
      [3],
      new Frame(
        [3, 3, 1, 2],
        [
          values([1], 0n, 1),
          values([2], 1n, 2),
          stamps([100n], 0n, 1),
          stamps([500n, 600n], 0n, 2),
        ],
      ),
    );
    expect(Array.from(fr.time(3))).toEqual([100n, 600n]);
  });

  it("should give a channel the time of its clock, which is not a channel", async () => {
    const fr = await read(
      [3],
      new Frame([3, 1], [values([1, 2], 0n, 1), stamps([5n, 6n], 0n, 1)]),
    );
    expect(fr.columns).toEqual([3]);
    expect(Array.from(fr.time(3))).toEqual([5n, 6n]);
  });

  it("should give a series the time series under its clock", async () => {
    const fr = await read(
      [3],
      new Frame([3, 1], [values([1], 0n, 1), stamps([5n], 0n, 1)]),
    );
    const time = fr.time(fr.get(3).series[0]);
    expect(Array.from(time)).toEqual([5n]);
    expect(time.alignment).toEqual(0n);
  });

  it("should give a series only the stamps at its own alignments", async () => {
    const fr = await read(
      [3],
      new Frame([3, 1], [values([2, 3], 1n, 1), stamps([5n, 6n, 7n, 8n], 0n, 1)]),
    );
    expect(Array.from(fr.time(3))).toEqual([6n, 7n]);
  });

  it("should give one time series per data series, with the same lengths", async () => {
    const fr = await read(
      [3],
      new Frame(
        [3, 3, 1, 1],
        [
          values([1, 2], 0n, 1),
          values([3], 10n, 1),
          stamps([5n, 6n], 0n, 1),
          stamps([9n, 10n], 10n, 1),
        ],
      ),
    );
    expect(fr.time(3).series.map((s) => s.length)).toEqual([2, 1]);
    expect(Array.from(fr.time(3))).toEqual([5n, 6n, 9n]);
  });

  it("should step through the alignments of a reduced read by its multiple", async () => {
    const data = new Series({
      data: new Float64Array([1, 2]),
      alignment: 4n,
      alignmentMultiple: 2n,
      clock: 1,
    });
    const time = new Series({
      data: new BigInt64Array([10n, 20n, 30n]),
      dataType: DataType.TIMESTAMP,
      alignment: 2n,
      alignmentMultiple: 2n,
      clock: 1,
    });
    const fr = await read([3], new Frame([3, 1], [data, time]));
    expect(Array.from(fr.time(3))).toEqual([20n, 30n]);
  });

  it("should give a series the time of its multiple beside raw time", async () => {
    // A limited read of a text channel beside d sends the raw time of their clock too.
    const data = new Series({
      data: new Float64Array([1, 2]),
      alignmentMultiple: 2n,
      clock: 1,
    });
    const time = new Series({
      data: new BigInt64Array([5n, 7n]),
      dataType: DataType.TIMESTAMP,
      alignmentMultiple: 2n,
      clock: 1,
    });
    const raw = stamps([5n, 6n, 7n, 8n], 0n, 1);
    const fr = await read([3], new Frame([3, 1, 1], [data, raw, time]));
    expect(Array.from(fr.time(3))).toEqual([5n, 7n]);
  });

  it("should fail for a series between the alignments of its time", async () => {
    // A series reduced from another start, as Pluto's reducer makes, is off the grid.
    const data = new Series({
      data: new Float64Array([1, 2]),
      alignmentMultiple: 2n,
      clock: 1,
    });
    const time = new Series({
      data: new BigInt64Array([5n, 7n]),
      dataType: DataType.TIMESTAMP,
      alignmentMultiple: 2n,
      clock: 1,
    });
    const fr = await read([3], new Frame([3, 1], [data, time]));
    const between = new Series({
      data: new Float64Array([9]),
      alignment: 1n,
      alignmentMultiple: 2n,
      clock: 1,
    });
    expect(() => fr.time(between)).toThrow(NotFoundError);
    expect(() => fr.time(between)).toThrow(
      "The frame holds no time for the series. The read marked it untimed",
    );
  });

  it("should fail for a channel whose time the frame does not hold", async () => {
    const fr = await read([3], new Frame([3], [values([1], 0n, 1)]));
    expect(() => fr.time(3)).toThrow(NotFoundError);
    expect(() => fr.time(3)).toThrow(
      "The frame holds no time for 3. The read marked it untimed",
    );
  });

  it("should say that a virtual channel has no time", async () => {
    const fr = await read([4], new Frame([4], [values([1], 0n, 0)]));
    expect(() => fr.time(4)).toThrow(
      "The frame holds no time for 4, which has no index",
    );
  });

  it("should hold a requested index as its channel and as time", async () => {
    const fr = await read(
      [1, 3],
      new Frame([1, 3], [stamps([5n, 6n], 0n, 1), values([1, 2], 0n, 1)]),
    );
    expect(Array.from(fr.get(1))).toEqual([5n, 6n]);
    expect(Array.from(fr.time(3))).toEqual([5n, 6n]);
    expect(Array.from(fr.time(1))).toEqual([5n, 6n]);
  });

  it("should keep the samples of an index that the read requests alone", async () => {
    const fr = await read([1], new Frame([1], [stamps([5n, 6n], 0n, 1)]));
    expect(Array.from(fr.get(1))).toEqual([5n, 6n]);
    expect(Array.from(fr.time(1))).toEqual([5n, 6n]);
  });

  it("should hold a calculation's index as its channel and as time", async () => {
    const fr = await read(
      [1, 4],
      new Frame([4, 1], [values([2], 0n, 1), stamps([5n], 0n, 1)]),
    );
    expect(Array.from(fr.get(1))).toEqual([5n]);
    expect(Array.from(fr.time(4))).toEqual([5n]);
  });

  it("should give the time of a channel read by name", async () => {
    const fr = await read(
      ["d"],
      new Frame([3, 1], [values([1], 0n, 1), stamps([5n], 0n, 1)]),
    );
    expect(Array.from(fr.time("d"))).toEqual([5n]);
  });

  it("should give time no samples when the frame holds no series for it", async () => {
    const fr = await read(
      ["d"],
      new Frame([3, 1], [values([1], 0n, 1), stamps([5n], 0n, 1)]),
    );
    expect(fr.get("time").length).toBe(0);
  });

  it("should read a channel that takes the name time", () => {
    const fr = new Frame({ time: values([1.5], 0n, 0) });
    expect(Array.from(fr.get("time"))).toEqual([1.5]);
  });
});
