// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { EOF, type WebSocketClient } from "@synnaxlabs/freighter";
import { type CrudeSeries, DataType, Series, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { channel } from "@/channel";
import { framer } from "@/framer";
import {
  type ChannelRetriever,
  channelsOfWrite,
  ReadAdapter,
  scopeAlignments,
  WriteAdapter,
} from "@/framer/adapter";
import { AccessDeniedError, Frame, NotFoundError, Unreachable } from "@/index";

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

describe("A time that the read did not bring", () => {
  type ClockReader = (clock: channel.Key) => Promise<void>;
  const untimed = (): Frame => new Frame([3], [values([1, 2], 0n, 1)]);
  const DENIED =
    "No access to the time of d. Its times are on channel 1. Ask an administrator for " +
    "access to that channel. You can still read the values of d";

  // open returns an adapter over keys and the clocks that it asked the Core about.
  const open = async (keys: channel.Key[] | channel.Name[], answer: ClockReader) => {
    const asked: channel.Key[] = [];
    const adapter = await ReadAdapter.open(retrieveChannels, keys, async (clock) => {
      asked.push(clock);
      await answer(clock);
    });
    return { adapter, asked };
  };
  const refuse: ClockReader = async () => {
    throw new AccessDeniedError("no access");
  };

  it.each([[[3]], [["d"]]])(
    "should name the channel and its clock when the Core refuses the clock of %s",
    async (keys) => {
      const { adapter, asked } = await open(keys, refuse);
      const fr = await adapter.adaptStored(untimed());
      const copy = new Frame();
      copy.push(fr);
      for (const f of [fr, new Frame(fr), copy]) {
        const col = keys[0];
        expect(() => f.time(col as channel.Key)).toThrow(AccessDeniedError);
        expect(() => f.time(col as channel.Key)).toThrow(DENIED);
        expect(() => f.time(f.series[0])).toThrow(DENIED);
        expect(Array.from(f.get(col as channel.Key))).toEqual([1, 2]);
      }
      expect(asked).toEqual([1]);
    },
  );

  it("should not wait for the Core in a live frame", async () => {
    const answer = Promise.withResolvers<void>();
    const { adapter, asked } = await open([3], async () => await answer.promise);
    const fr = adapter.adapt(untimed(), true);
    expect(asked).toEqual([]);
    expect(() => fr.time(3)).toThrow(NotFoundError);
    answer.reject(new AccessDeniedError("no access"));
    await vi.waitFor(() => expect(() => fr.time(3)).toThrow(DENIED));
    expect(asked).toEqual([1]);
  });

  it.each([
    ["allows the clock", async () => {}],
    [
      "has no such clock",
      async () => {
        throw new NotFoundError("gone");
      },
    ],
    [
      "is away",
      async () => {
        throw new Unreachable();
      },
    ],
  ])("should not blame access when the Core %s", async (_, answer) => {
    const { adapter, asked } = await open([3], answer);
    const fr = await adapter.adaptStored(untimed());
    expect(() => fr.time(3)).toThrow(NotFoundError);
    expect(asked).toEqual([1]);
  });

  it.each([
    [
      "the frame holds",
      [3],
      [
        [3, 1],
        [values([1], 0n, 1), stamps([5n], 0n, 1)],
      ],
    ],
    ["the read asks for as a channel", [3, 1], [[3], [values([1], 0n, 1)]]],
    ["no sample needs", [3], [[3], [values([], 0n, 1)]]],
    ["the channel does not have", [4], [[4], [values([1], 0n, 0)]]],
  ] as Array<[string, channel.Key[], [channel.Key[], Series[]]]>)(
    "should not ask about a time that %s",
    async (_, keys, [cols, series]) => {
      const { adapter, asked } = await open(keys, refuse);
      await adapter.adaptStored(new Frame(cols, series));
      expect(asked).toEqual([]);
    },
  );
});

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

describe("A streamed frame of a calculation", () => {
  const frame = (): Frame =>
    new Frame([4, 1], [values([1, 2], 0n, 1), stamps([5n, 6n], 0n, 1)]);

  it("should time the calculation and hold no column of the index", async () => {
    const adapter = await ReadAdapter.open(retrieveChannels, [1, 3, 4]);
    const fr = adapter.adapt(frame(), true);
    expect(fr.columns).toEqual([4]);
    expect(Array.from(fr.time(4))).toEqual([5n, 6n]);
  });

  it("should keep the column of the index in a frame of stored channels", async () => {
    const adapter = await ReadAdapter.open(retrieveChannels, [1, 3, 4]);
    const stored = new Frame([3, 1], [values([1], 0n, 1), stamps([5n], 0n, 1)]);
    expect(adapter.adapt(stored, true).columns).toEqual([3, 1]);
  });

  it("should keep the column of the index beside a stored channel", async () => {
    const adapter = await ReadAdapter.open(retrieveChannels, [1, 3, 4]);
    const both = new Frame(
      [3, 4, 1],
      [values([3], 0n, 1), values([1], 0n, 1), stamps([5n], 0n, 1)],
    );
    expect(adapter.adapt(both, true).columns).toEqual([3, 4, 1]);
  });

  it("should keep the column of the index in a read", async () => {
    expect((await read([1, 4], frame())).columns).toEqual([4, 1]);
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

  it("should give a series its time from the one series that holds it whole", async () => {
    const fr = await read(
      [3],
      new Frame(
        [3, 1, 1],
        [
          values([3, 4, 5], 2n, 1),
          stamps([1n, 2n, 3n, 4n, 5n, 6n], 0n, 1),
          stamps([3n, 4n], 2n, 1),
        ],
      ),
    );
    expect(fr.time(3).series).toHaveLength(1);
    expect(Array.from(fr.time(3))).toEqual([3n, 4n, 5n]);
  });

  it("should give the first of two time series that start at one alignment", async () => {
    const fr = await read(
      [3],
      new Frame([3, 1], [values([1], 0n, 1), stamps([5n], 0n, 1)]),
    );
    fr.push(
      await read([3], new Frame([3, 1], [values([1], 0n, 1), stamps([6n], 0n, 1)])),
    );
    expect(Array.from(fr.time(3))).toEqual([5n, 5n]);
  });

  it("should not look at every time series for each data series", async () => {
    const count = 1024;
    const each = Array.from({ length: count }, (_, i) => i);
    const fr = await read(
      [3],
      new Frame(
        [...each.map(() => 3), ...each.map(() => 1)],
        [
          ...each.map((i) => values([i], BigInt(2 * i), 1)),
          ...each.map((i) => stamps([BigInt(i)], BigInt(2 * i), 1)),
        ],
      ),
    );
    const lengths = vi.spyOn(Series.prototype, "length", "get");
    try {
      expect(fr.time(3).series).toHaveLength(count);
      expect(lengths.mock.calls.length).toBeLessThan(32 * count);
    } finally {
      lengths.mockRestore();
    }
    expect(Array.from(fr.time(3))).toEqual(each.map(BigInt));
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

  describe("when a read gives a requested index in other steps than its channel", () => {
    // joined returns the frames of the steps of one read of the index and channel 3.
    const joined = async (...steps: Frame[]): Promise<Frame> => {
      const adapter = await ReadAdapter.open(retrieveChannels, [1, 3]);
      const out = new Frame();
      steps.forEach((step) => out.push(adapter.adapt(step)));
      return out;
    };

    it("should join the time of a series from the steps of the index", async () => {
      const fr = await joined(
        new Frame([1], [stamps([5n, 6n], 10n, 1)]),
        new Frame([1, 3], [stamps([7n, 8n], 12n, 1), values([1, 2, 3, 4], 11n, 1)]),
        new Frame([1], [stamps([9n, 10n], 14n, 1)]),
      );
      const [time] = fr.time(3).series;
      expect(Array.from(time)).toEqual([6n, 7n, 8n, 9n]);
      expect(time.dataType).toEqual(DataType.TIMESTAMP);
      expect(time.alignment).toBe(11n);
      expect(time.clock).toBe(1);
      expect(Array.from(fr.get(1))).toEqual([5n, 6n, 7n, 8n, 9n, 10n]);
    });

    it("should fail for a series when the steps leave out one of its stamps", async () => {
      const fr = await joined(
        new Frame([1, 3], [stamps([5n, 6n], 10n, 1), values([1, 2, 3, 4], 10n, 1)]),
        new Frame([1], [stamps([8n], 13n, 1)]),
      );
      expect(() => fr.time(3)).toThrow(NotFoundError);
    });
  });

  describe("when a frame joins contiguous reads", () => {
    const casesZ = z.object({
      cases: z.array(
        z.object({
          name: z.string(),
          frames: z.array(
            z.object({
              clock: z.number(),
              alignment: z.number(),
              values: z.number().array().nullable(),
              times: z.number().array().nullable(),
            }),
          ),
          lookups: z.array(
            z.object({
              frame: z.number(),
              start: z.number(),
              end: z.number(),
              times: z.union([z.number().array(), z.enum(["missing", "conflict"])]),
            }),
          ),
        }),
      ),
    });
    // The cases that the Python client shares.
    const { cases } = casesZ.parse(
      JSON.parse(
        readFileSync(
          new URL(
            "../../../../../core/testdata/frametimes/vectors.json",
            import.meta.url,
          ),
          "utf-8",
        ),
      ),
    );

    it.each(cases)("should give the times of $name", async ({ frames, lookups }) => {
      const adapter = await ReadAdapter.open(retrieveChannels, [4]);
      const joined = new Frame();
      const reads = frames.map(({ clock, alignment, values: samples, times }) => {
        const at = BigInt(alignment);
        const data = values(samples ?? [], at, clock);
        const time = stamps((times ?? []).map(BigInt), at, clock);
        scopeAlignments([data, time]);
        if (samples != null) joined.push(4, data);
        if (times != null) joined.push(clock, time);
        return data;
      });
      const frame = adapter.adapt(joined);
      lookups.forEach(({ frame: i, start, end, times }) => {
        const cut = reads[i].slice(start, end);
        if (times === "missing")
          expect(() => frame.time(cut)).toThrow("The frame holds no time for");
        else if (times === "conflict")
          expect(() => frame.time(cut)).toThrow("two times for one sample");
        else expect(Array.from(frame.time(cut))).toEqual(times.map(BigInt));
      });
    });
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
      "The frame holds no time for the series. The read marked it untimed, or its " +
        "stamps are in another frame of the read. To get them in this frame, " +
        "leave its index out of the read",
    );
  });

  it("should fail for a channel whose time the frame does not hold", async () => {
    const fr = await read([3], new Frame([3], [values([1], 0n, 1)]));
    expect(() => fr.time(3)).toThrow(NotFoundError);
    expect(() => fr.time(3)).toThrow(
      "The frame holds no time for 3. The read marked it untimed, or its " +
        "stamps are in another frame of the read. To get them in this frame, " +
        "leave its index out of the read",
    );
  });

  it("should say that a virtual channel has no time", async () => {
    const fr = await read([4], new Frame([4], [values([1], 0n, 0)]));
    expect(() => fr.time(4)).toThrow(
      "The frame holds no time for 4, which has no clock",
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

const payload = (
  key: channel.Key,
  index: channel.Key,
  more: Pick<Partial<channel.New>, "name" | "dataType" | "isIndex" | "virtual"> = {},
): channel.Payload =>
  new channel.Channel({
    key,
    name: `d${key}`,
    dataType: DataType.FLOAT64,
    index,
    ...more,
  }).payload;

const indexPayload = (key: channel.Key, name: string): channel.Payload =>
  payload(key, key, { name, dataType: DataType.TIMESTAMP, isIndex: true });

// openWrite returns the adapter of a writer open on channels. Any later lookup fails.
const openWrite = async (
  channels: channel.Params,
  found: channel.Payload[],
  clocks: channel.Key[],
  groups?: channel.Key[][],
): Promise<WriteAdapter> => {
  let opened = false;
  const adapter = await WriteAdapter.open(async (lookups) => {
    if (opened) throw new NotFoundError(`looked up ${lookups.join(", ")}`);
    opened = true;
    return found;
  }, channels);
  adapter.setClocks(clocks, groups);
  return adapter;
};

// columns returns the samples of each column of a frame with one series for each.
const columns = (fr: Frame): Record<string, number[]> => {
  expect(new Set<channel.Lookup>(fr.columns).size).toEqual(fr.columns.length);
  return Object.fromEntries(
    fr.columns.map((c, i) => [c, Array.from(fr.series[i].data, Number)]),
  );
};

describe("the time of a write", () => {
  const stored = payload(3, 1, { name: "d" });

  it.each<[string, channel.Params | framer.CrudeFrame | Record<string, CrudeSeries>]>([
    ["a record", { time: [5n, 6n], d: [1, 2] }],
    ["a record of keys", { time: [new TimeStamp(5), new TimeStamp(6)], 3: [1, 2] }],
    [
      "a frame",
      new Frame(["time", "d"], [stamps([5n, 6n], 0n, 0), values([1, 2], 0n, 0)]),
    ],
    [
      "a map",
      new Map([
        ["time", stamps([5n, 6n], 0n, 0)],
        ["d", values([1, 2], 0n, 0)],
      ]),
    ],
  ])("should send the time under the clock of the channel of %s", async (_, data) => {
    const adapter = await openWrite(["d"], [stored], [1]);
    const fr = await adapter.adapt(data);
    expect(columns(fr)).toEqual({ 3: [1, 2], 1: [5, 6] });
    const [time] = fr.get(1).series;
    expect(time.dataType.equals(DataType.TIMESTAMP)).toBe(true);
    expect(time.clock).toEqual(1);
    expect(() => adapter.encode(fr)).not.toThrow();
  });

  it("should send the time under the clock of the channel of a list", async () => {
    const adapter = await openWrite(["d"], [stored], [1]);
    const fr = await adapter.adapt(
      ["time", "d"],
      [
        [5n, 6n],
        [1, 2],
      ],
    );
    expect(columns(fr)).toEqual({ 3: [1, 2], 1: [5, 6] });
  });

  describe.each([
    ["an index of the writer", [1, 3], [indexPayload(1, "stamps"), stored], 0],
    ["a clock outside the writer", [3], [stored], 1],
  ])("on %s", (_, channels, found, clock) => {
    it.each([
      ["int64", new BigInt64Array([5n, 6n])],
      ["float64", new Float64Array([5, 6])],
    ])("should convert %s samples to timestamps", async (_, samples) => {
      const adapter = await openWrite(channels, found, [1]);
      const fr = await adapter.adapt({ time: new Series(samples), 3: [1, 2] });
      expect(fr.series[1].dataType.equals(DataType.TIMESTAMP)).toBe(true);
      expect(columns(fr)).toEqual({ 3: [1, 2], 1: [5, 6] });
    });

    it("should drop the clock that a time from a read names", async () => {
      const adapter = await openWrite(channels, found, [1]);
      const fr = await adapter.adapt({ time: stamps([5n], 0n, 77), 3: [1] });
      expect(fr.series[1].clock).toEqual(clock);
    });

    it("should refuse a time that holds text", async () => {
      const adapter = await openWrite(channels, found, [1]);
      await expect(adapter.adapt({ time: new Series(["a"]), 3: [1] })).rejects.toThrow(
        /cannot hold string samples/,
      );
    });
  });

  it("should send one time for each clock of the write", async () => {
    const adapter = await openWrite(
      [3, 4, 5, 6],
      [stored, payload(4, 1), payload(5, 2), payload(6, 7)],
      [1, 2, 7],
    );
    const fr = await adapter.adapt({ time: [5n], 3: [1], 4: [2], 5: [3] });
    expect(columns(fr)).toEqual({ 3: [1], 4: [2], 5: [3], 1: [5], 2: [5] });
  });

  it("should send the time as the samples of an index that the writer holds", async () => {
    const adapter = await openWrite([1, 3], [indexPayload(1, "stamps"), stored], [1]);
    const fr = await adapter.adapt({ time: [5n], 3: [1] });
    expect(columns(fr)).toEqual({ 3: [1], 1: [5] });
  });

  it("should keep the time given for an index, and fill only the other clock", async () => {
    const adapter = await openWrite(
      ["stamps", "d", "d4"],
      [indexPayload(2, "stamps"), stored, payload(4, 2)],
      [1, 2],
    );
    const fr = await adapter.adapt({ time: [5n], d: [1], stamps: [9n], d4: [2] });
    expect(columns(fr)).toEqual({ 3: [1], 2: [9], 4: [2], 1: [5] });
  });

  it.each<[string, Record<string, CrudeSeries>, Record<string, number[]>]>([
    ["one group", { time: [5n], 3: [1] }, { 3: [1], 1: [5] }],
    ["another group", { time: [5n], 4: [1] }, { 4: [1], 2: [5] }],
    [
      "all groups",
      { time: [5n], 3: [1], 4: [2], 5: [3] },
      { 3: [1], 4: [2], 5: [3], 1: [5], 2: [5] },
    ],
    ["a channel on another index", { time: [5n], 8: [1] }, { 8: [1], 1: [5] }],
    [
      "a group beside an index in no group",
      { time: [5n], 3: [1], 6: [9n] },
      { 3: [1], 6: [9], 1: [5] },
    ],
  ])("should send the time once for each clock of %s", async (_, data, want) => {
    // Groups 1 and 3 share an index, so they share a clock.
    const adapter = await openWrite(
      [3, 4, 5, 8, 6],
      [stored, payload(4, 2), payload(5, 1), payload(8, 7), indexPayload(6, "stamps")],
      [1, 2, 1],
      [[3, 8], [4], [5]],
    );
    expect(columns(await adapter.adapt(data))).toEqual(want);
  });

  it.each<[string, Record<string, CrudeSeries>, Record<string, number[]>]>([
    ["alone", { time: [5n], 4: [1] }, { 4: [1], 2: [5] }],
    [
      "beside a group on other index channels",
      { time: [5n], 3: [1], 8: [2], 4: [3] },
      { 3: [1], 8: [2], 4: [3], 1: [5], 2: [5] },
    ],
    [
      "beside a group that its index channel also times",
      { time: [5n], 3: [1], 8: [2], 9: [3] },
      { 3: [1], 8: [2], 9: [3], 1: [5] },
    ],
  ])(
    "should send the time of a channel with an index channel and no group %s",
    async (_, data, want) => {
      const adapter = await openWrite(
        [3, 8, 4, 9],
        [stored, payload(8, 7), payload(4, 2), payload(9, 7)],
        [1],
        [[3, 8]],
      );
      const fr = await adapter.adapt(data);
      expect(columns(fr)).toEqual(want);
      expect(() => adapter.encode(fr)).not.toThrow();
    },
  );

  it("should refuse a time for a virtual channel in a group", async () => {
    const adapter = await openWrite([4, 3], [CALC, stored], [1], [[4, 3]]);
    await expect(adapter.adapt({ time: [5n], 4: [1] })).rejects.toThrow(/use its key/);
  });

  it("should send the time of a channel with no index under the clock from the Core", async () => {
    const adapter = await openWrite([3, 4], [stored, payload(4, 0)], [1, 9]);
    const fr = await adapter.adapt({ time: [5n], 4: [1] });
    expect(columns(fr)).toEqual({ 4: [1], 9: [5] });
  });

  it("should refuse an open that names time", async () => {
    await expect(
      openWrite(["time", "d"], [indexPayload(1, "time"), stored], [1]),
    ).rejects.toThrow(
      '"time" is not a channel. Writes take time under "time", and frame.time(channel) gives a channel\'s time.',
    );
  });

  it("should write a channel named time by its key", async () => {
    const adapter = await openWrite(
      [5, "d"],
      [payload(5, 1, { name: "time" }), stored],
      [1],
    );
    expect(columns(await adapter.adapt({ time: [5n], 5: [7], d: [1] }))).toEqual({
      5: [7],
      3: [1],
      1: [5],
    });
  });

  it.each<[string, Record<string, CrudeSeries>]>([
    ["alone", { time: [5n] }],
    ["beside its index", { time: [5n], 1: [6n], 3: [1] }],
    ["beside a virtual channel", { time: [5n], 4: [1] }],
  ])("should refuse a time %s", async (_, data) => {
    const adapter = await openWrite(
      [1, 3, 4],
      [indexPayload(1, "stamps"), stored, CALC],
      [1],
    );
    await expect(adapter.adapt(data)).rejects.toThrow(/use its key/);
  });

  it("should refuse a write of the time as one channel", async () => {
    const adapter = await openWrite([3], [stored], [1]);
    await expect(adapter.adapt("time", [5n])).rejects.toThrow(/use its key/);
  });

  it("should refuse a time beside a virtual channel whose record names an index", async () => {
    const adapter = await openWrite(
      [3, 4],
      [stored, payload(4, 1, { virtual: true })],
      [1],
    );
    await expect(adapter.adapt({ time: [5n], 4: [1] })).rejects.toThrow(/use its key/);
  });

  it("should name a frame column that the writer does not hold, not the time", async () => {
    const adapter = await openWrite(["d"], [stored], [1]);
    const fr = new Frame(["time", "x"], [stamps([5n], 0n, 0), values([1], 0n, 0)]);
    await expect(adapter.adapt(fr)).rejects.toThrow(/Channel x was not provided/);
  });

  // createClient returns a client whose Core replies to an open with clocks, and the
  // requests that it got.
  const createClient = (clocks?: channel.Key[] | null, found = stored) => {
    const requests: framer.WriteRequest[] = [];
    const replies: framer.WriterCommand[] = [];
    let closed = false;
    let wake = Promise.withResolvers<void>();
    const stream = {
      send: async (req: framer.WriteRequest) => {
        requests.push(req);
        if (req.command !== framer.WriterCommand.Write) replies.push(req.command);
        wake.resolve();
      },
      closeSend: () => {
        closed = true;
        wake.resolve();
      },
      received: () => replies.length > 0 || closed,
      receive: async () => {
        while (replies.length === 0 && !closed) {
          await wake.promise;
          wake = Promise.withResolvers<void>();
        }
        const command = replies.shift();
        if (command == null) throw new EOF();
        return { command, end: TimeStamp.ZERO, authorized: true, clocks };
      },
    };
    const transport = { withCodec: () => transport, stream: async () => stream };
    const client = new framer.Client({
      stream: transport as unknown as WebSocketClient,
      retrieveChannels: async (lookups: channel.Lookup[]) =>
        lookups.map((l) => {
          if (l !== "d") throw new NotFoundError(`looked up ${l}`);
          return found;
        }),
    } as unknown as ConstructorParameters<typeof framer.Client>[0]);
    return { client, requests };
  };

  it("should send the time of a writer under the clock in the reply to its open", async () => {
    const { client, requests } = createClient([9], payload(3, 0, { name: "d" }));
    const writer = await client.openWriter("d");
    await writer.write({ time: [5n], d: [1] });
    await writer.close();
    expect(requests[1].frame?.keys).toEqual([3, 9]);
  });

  it.each([[null], [undefined]])(
    "should open when the Core replies with %s clocks",
    async (clocks) => {
      const { client, requests } = createClient(clocks);
      const writer = await client.openWriter("d");
      await writer.write({ time: [5n], d: [1] });
      await writer.close();
      expect(requests[1].frame?.keys).toEqual([3, 1]);
    },
  );

  it("should leave the time out of the channels that a one-call write opens", async () => {
    const { client, requests } = createClient([1]);
    await client.write(5, { time: [5n], d: [1] });
    expect(requests[0].config?.keys).toEqual([3]);
    expect(requests[1].frame?.keys).toEqual([3, 1]);
  });

  it("should open a one-call write on its channels, without the time", () => {
    expect(channelsOfWrite(["a", "time"])).toEqual(["a"]);
    expect(channelsOfWrite("a")).toEqual(["a"]);
    expect(channelsOfWrite([3])).toEqual([3]);
  });

  it.each<[channel.Params]>([["time"], [["time"]]])(
    "should refuse a one-call write of only %s",
    (cols) => {
      expect(() => channelsOfWrite(cols)).toThrow(/use its key/);
    },
  );
});
