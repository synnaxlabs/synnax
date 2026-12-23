// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type CrudeSeries, DataType, id, Series, TimeStamp } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import { channel } from "@/channel";
import {
  type ChannelRetriever,
  type CrudeSamples,
  ReadAdapter,
  WriteAdapter,
} from "@/framer/adapter";
import { Frame, NotFoundError, ValidationError } from "@/index";
import { createOldChannels, createTestClient } from "@/testutil";

const client = createTestClient();
const retrieveChannels: ChannelRetriever = async (lookups) =>
  (
    await client.channels.lookUp(lookups, {
      includePath: lookups.some((l) => typeof l === "string"),
    })
  ).map((ch) => ({
    ...ch.payload,
    path: ch.path,
  }));

/** Creates a channel in a new folder, and returns it with its path. */
const createInFolder = async (
  folderName: string = id.create(),
): Promise<{ ch: channel.Channel; path: string }> => {
  const folder = await client.groups.create({ name: folderName, scope: "channel" });
  const ch = await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT32,
    virtual: true,
  });
  await client.batch.send(client.channels.setGroupRequest(ch.key, folder.key));
  return { ch, path: `${folder.name}.${ch.name}` };
};

interface UpdateContext {
  adapter: () => { update: (channels: channel.Params) => Promise<boolean> };
  timeCh: () => channel.Channel;
  dataCh: () => channel.Channel;
}

/** Tests whether an adapter's update reports a change to its channels. */
const itReportsUpdates = ({ adapter, timeCh, dataCh }: UpdateContext): void => {
  it("should return false when updating with the same channels", async () => {
    const hasChanged = await adapter().update([timeCh().key, dataCh().key]);
    expect(hasChanged).toBe(false);
  });

  it("should return true when adding a new channel", async () => {
    const [newCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeCh().key,
      },
    ]);
    const hasChanged = await adapter().update([timeCh().key, dataCh().key, newCh.key]);
    expect(hasChanged).toBe(true);
  });

  it("should return true when removing a channel", async () => {
    const hasChanged = await adapter().update([timeCh().key]);
    expect(hasChanged).toBe(true);
  });

  it("should return true when replacing channels", async () => {
    const [newCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeCh().key,
      },
    ]);
    const hasChanged = await adapter().update([timeCh().key, newCh.key]);
    expect(hasChanged).toBe(true);
  });

  it("should return false when updating with same channels in different order", async () => {
    await adapter().update([timeCh().key, dataCh().key]);
    const hasChanged = await adapter().update([dataCh().key, timeCh().key]);
    expect(hasChanged).toBe(false);
  });

  it("should return false when updating with channel names that resolve to same keys", async () => {
    await adapter().update([timeCh().key, dataCh().key]);
    const hasChanged = await adapter().update([timeCh().name, dataCh().name]);
    expect(hasChanged).toBe(false);
  });
};

describe("WriteFrameAdapter", () => {
  let timeCh: channel.Channel;
  let dataCh: channel.Channel;
  let adapter: WriteAdapter;

  beforeAll(async () => {
    [timeCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      },
    ]);
    [dataCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeCh.key,
      },
    ]);

    adapter = await WriteAdapter.open(retrieveChannels, [timeCh.key, dataCh.key]);
  });

  it("should correctly adapt a record of keys to single values", async () => {
    const ts = TimeStamp.now().valueOf();
    const res = await adapter.adapt({ [timeCh.key]: ts, [dataCh.key]: 1 });
    expect(res.columns).toHaveLength(2);
    expect(res.series).toHaveLength(2);
    expect(res.get(timeCh.key)).toHaveLength(1);
    expect(res.get(dataCh.key)).toHaveLength(1);
    expect(res.get(timeCh.key).at(0)).toEqual(ts);
    expect(res.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should correctly adapt a record of names to single values", async () => {
    const ts = TimeStamp.now().valueOf();
    const res2 = await adapter.adapt({ [timeCh.name]: ts, [dataCh.name]: 1 });
    expect(res2.columns).toHaveLength(2);
    expect(res2.series).toHaveLength(2);
    expect(res2.get(timeCh.key)).toHaveLength(1);
    expect(res2.get(dataCh.key)).toHaveLength(1);
    expect(res2.get(timeCh.key).at(0)).toEqual(ts);
    expect(res2.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should correctly adapt a single name to a single series", async () => {
    const res3 = await adapter.adapt(dataCh.name, new Series(1));
    expect(res3.columns).toHaveLength(1);
    expect(res3.series).toHaveLength(1);
    expect(res3.get(dataCh.key)).toHaveLength(1);
    expect(res3.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should read a name pattern as an exact channel name", async () => {
    const pattern = `(${timeCh.name}|${dataCh.name})`;
    const adapt = adapter.adapt(pattern, new Series(1));
    await expect(adapt).rejects.toThrow(NotFoundError);
    await expect(adapt).rejects.toThrow(`${pattern} does not exist`);
  });

  it("should correctly adapt multiple names to multiple series", async () => {
    const ts = TimeStamp.now().valueOf();
    const res4 = await adapter.adapt(
      [timeCh.name, dataCh.name],
      [new Series(ts), new Series(1)],
    );
    expect(res4.get(timeCh.key)).toHaveLength(1);
    expect(res4.get(dataCh.key)).toHaveLength(1);
    expect(res4.get(timeCh.key).at(0)).toEqual(ts);
    expect(res4.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should refuse a different number of series than channels", async () => {
    await expect(adapter.adapt([dataCh.key], [1, 2, 3])).rejects.toThrow(
      "Received 1 channels but 3 series.",
    );
    await expect(adapter.adapt([dataCh.key, timeCh.key], [[1]])).rejects.toThrow(
      "Received 2 channels but 1 series.",
    );
  });

  it("should correctly adapt a frame keyed by name", async () => {
    const ts = TimeStamp.now().valueOf();
    const fr = new Frame({
      [timeCh.name]: new Series(ts),
      [dataCh.name]: new Series(1),
    });
    const res = await adapter.adapt(fr);
    expect(res.columns).toHaveLength(2);
    expect(res.series).toHaveLength(2);
    expect(res.get(timeCh.key).at(0)).toEqual(ts);
    expect(res.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should key a frame column by a path that names a channel of a writer opened by key", async () => {
    const { ch, path } = await createInFolder();
    const byKey = await WriteAdapter.open(retrieveChannels, [ch.key]);
    const res = await byKey.adapt(
      new Frame({ [path]: new Series(new Float32Array([1])) }),
    );
    expect(res.columns).toEqual([ch.key]);
  });

  it("should refuse a frame column that names no channel of the writer", async () => {
    const { ch } = await createInFolder();
    const other = await createInFolder();
    const byKey = await WriteAdapter.open(retrieveChannels, [ch.key]);
    for (const col of [other.path, id.create()])
      await expect(
        byKey.adapt(new Frame({ [col]: new Series(new Float32Array([1])) })),
      ).rejects.toThrow(
        "was not provided in the list of channels when opening the writer",
      );
  });

  it("should adapt a record keyed by the path that the writer opened with", async () => {
    const { ch, path } = await createInFolder();
    const byPath = await WriteAdapter.open(retrieveChannels, [path]);
    const res = await byPath.adapt({ [path]: 1 });
    expect(res.get(ch.key).at(0)).toEqual(1);
  });

  describe("a record property of digits", () => {
    const payload = (key: channel.Key, name: string): channel.Payload =>
      channel.payloadZ.parse({
        key,
        name,
        dataType: "float32",
        virtual: true,
        isIndex: false,
        index: 0,
        leaseholder: 1,
      });
    const named = payload(65538, "65539");
    const keyed = payload(65539, "other");
    const openByKey = async (channels: channel.Payload[]): Promise<WriteAdapter> =>
      await WriteAdapter.open(
        async (lookups) =>
          lookups.map((l) => {
            const found = channels.find(({ key }) => key === l);
            if (found == null) throw new NotFoundError(`${l} does not exist`);
            return found;
          }),
        channels.map(({ key }) => key),
      );

    it.each([
      ["the name of a channel of the writer", named],
      ["a key when no channel of the writer has the name", keyed],
    ])("should be %s", async (_, ch) => {
      const byKey = await openByKey([ch]);
      expect((await byKey.adapt({ "65539": 1 })).columns).toEqual([ch.key]);
      expect(await byKey.adaptParams(byKey.recordLookups(["65539"]))).toEqual([ch.key]);
    });

    it("should fail when it is the name of one channel of the writer and the key of another", async () => {
      const both = await openByKey([named, keyed]);
      await expect(both.adapt({ 65539: 1 })).rejects.toThrow(
        "65539 is the name of channel 65538 and the key of channel other",
      );
      expect((await both.adapt(new Map([[65539, new Series(1)]]))).columns).toEqual([
        65539,
      ]);
    });

    it("should fail in a frame when it is the name of one channel of the writer and the key of another", async () => {
      const both = await openByKey([named, keyed]);
      await expect(both.adapt(new Frame({ 65539: new Series(1) }))).rejects.toThrow(
        "65539 is the name of channel 65538 and the key of channel other, and the writer holds both. Write a map or a list",
      );
      expect((await both.adapt([65539], [1])).columns).toEqual([65539]);
      const alone = await openByKey([keyed]);
      expect((await alone.adapt(new Frame({ 65539: new Series(1) }))).columns).toEqual([
        65539,
      ]);
    });
  });

  it("should adapt a record keyed by a path whose folder name starts with digits", async () => {
    const { ch, path } = await createInFolder(`2024_${id.create()}`);
    const byPath = await WriteAdapter.open(retrieveChannels, [path]);
    const res = await byPath.adapt({ [path]: 1 });
    expect(res.get(ch.key).at(0)).toEqual(1);
  });

  it("should not modify a frame keyed by key", async () => {
    const ts = TimeStamp.now().valueOf();
    const fr = new Frame({ [timeCh.key]: new Series(ts), [dataCh.key]: new Series(1) });
    const res = await adapter.adapt(fr);
    expect(res.columns).toHaveLength(2);
    expect(res.series).toHaveLength(2);
    expect(res.get(timeCh.key).at(0)).toEqual(ts);
    expect(res.get(dataCh.key).at(0)).toEqual(1);
  });

  it("should correctly adapt a map of series", async () => {
    const ts = TimeStamp.now().valueOf();
    const m = new Map();
    m.set(timeCh.key, new Series(ts));
    const res = await adapter.adapt(m);
    expect(res.columns).toHaveLength(1);
    expect(res.series).toHaveLength(1);
    expect(res.get(timeCh.key)).toHaveLength(1);
    expect(res.get(timeCh.key).at(0)).toEqual(ts);
  });

  it("should correctly adapt a name and JSON value", async () => {
    const jsonChannel = await client.channels.create({
      name: id.create(),
      dataType: DataType.JSON,
      virtual: true,
    });
    const adapter = await WriteAdapter.open(retrieveChannels, [jsonChannel.key]);
    const res = await adapter.adapt(jsonChannel.name, [{ dog: "blue" }]);
    expect(res.columns).toHaveLength(1);
    expect(res.series).toHaveLength(1);
    expect(res.get(jsonChannel.key)).toHaveLength(1);
    expect(res.get(jsonChannel.key).at(0)).toEqual({ dog: "blue" });
  });

  it("should correctly adapt a name and a json typed series", async () => {
    const jsonChannel = await client.channels.create({
      name: id.create(),
      dataType: DataType.JSON,
      virtual: true,
    });
    const adapter = await WriteAdapter.open(retrieveChannels, [jsonChannel.key]);
    const res = await adapter.adapt(jsonChannel.name, new Series([{ dog: "blue" }]));
    expect(res.columns).toHaveLength(1);
    expect(res.series).toHaveLength(1);
    expect(res.get(jsonChannel.key)).toHaveLength(1);
    expect(res.get(jsonChannel.key).at(0)).toEqual({ dog: "blue" });
  });

  it("should correctly adapt a numeric value to a BigInt keyed by key", async () => {
    const bigIntCh = await client.channels.create({
      name: id.create(),
      dataType: DataType.INT64,
      virtual: true,
    });
    const res = await adapter.adapt({
      [bigIntCh.key]: 12,
    });
    expect(res.get(bigIntCh.key).at(0)).toEqual(12n);
  });

  describe("adaptParams", () => {
    it("should correctly adapt generic object keys", async () => {
      const res = await adapter.adaptParams([timeCh.name, dataCh.name]);
      expect(res).toContain(timeCh.key);
      expect(res).toContain(dataCh.key);
    });
  });

  describe("update", () => {
    itReportsUpdates({
      adapter: () => adapter,
      timeCh: () => timeCh,
      dataCh: () => dataCh,
    });
  });
});

describe.for([DataType.BYTES, DataType.VIDEO])("writes to a %s channel", (dataType) => {
  const KEY = 1;
  // The first sample is shorter than a length prefix and is not valid UTF-8.
  const SAMPLES = [new Uint8Array([0xff, 0x00, 0xfe]), new Uint8Array([1, 2, 3, 4, 5])];
  const [SAMPLE] = SAMPLES;
  const payload = channel.payloadZ.parse({
    key: KEY,
    name: "blob",
    dataType,
    leaseholder: 1,
    virtual: true,
  });
  let adapter: WriteAdapter;

  beforeAll(async () => {
    adapter = await WriteAdapter.open(async () => [payload], [KEY]);
  });

  // Returns the samples that a reader of the encoded frame gets.
  const decoded = (frame: Frame): unknown[] => [
    ...new Frame(adapter.codec.decode(adapter.encode(frame))).get(KEY),
  ];

  it("should write one Uint8Array as one sample", async () => {
    expect(decoded(await adapter.adapt(KEY, SAMPLE))).toEqual([SAMPLE]);
    expect(decoded(await adapter.adapt([KEY], [SAMPLE]))).toEqual([SAMPLE]);
    expect(decoded(await adapter.adapt({ [KEY]: SAMPLE }))).toEqual([SAMPLE]);
  });

  it("should write a list of Uint8Array as one sample each", async () => {
    expect(decoded(await adapter.adapt(KEY, SAMPLES))).toEqual(SAMPLES);
  });

  it("should write back the values of latest and at", async () => {
    const read = new Frame([KEY], [new Series(SAMPLES)]);
    const latest = read.latest() as Record<string, CrudeSeries>;
    expect(decoded(await adapter.adapt(latest))).toEqual([SAMPLES[1]]);
    expect(decoded(await adapter.adapt(read.at(0, true)))).toEqual([SAMPLE]);
  });

  it("should refuse an ArrayBuffer whose encoding is malformed", async () => {
    await expect(adapter.adapt(KEY, SAMPLE.buffer)).rejects.toThrow(
      "the length prefixes of the samples do not cover the bytes exactly",
    );
  });
});

describe("writes to a json channel", () => {
  const KEY = 1;
  const FLOAT_KEY = 2;
  const SAMPLE = { valve: "open", limits: [1, 2] };
  const create = (
    key: channel.Key,
    name: channel.Name,
    dataType: DataType,
  ): channel.Payload =>
    channel.payloadZ.parse({ key, name, dataType, leaseholder: 1, virtual: true });
  const channels = new Map([
    [KEY, create(KEY, "state", DataType.JSON)],
    [FLOAT_KEY, create(FLOAT_KEY, "pressure", DataType.FLOAT32)],
  ]);
  let adapter: WriteAdapter;

  beforeAll(async () => {
    adapter = await WriteAdapter.open(
      async (lookups) => lookups.map((l) => channels.get(Number(l))!),
      [KEY, FLOAT_KEY],
    );
  });

  // Adapts data for one channel in each form that write takes.
  const FORMS: [string, (key: channel.Key, data: CrudeSamples) => Promise<Frame>][] = [
    ["one channel", async (key, data) => await adapter.adapt(key, data)],
    ["a list of channels", async (key, data) => await adapter.adapt([key], [data])],
    ["a record", async (key, data) => await adapter.adapt({ [key]: data })],
  ];

  describe.each(FORMS)("as %s", (_, adapt) => {
    const samples = async (data: CrudeSamples): Promise<unknown[]> => [
      ...(await adapt(KEY, data)).get(KEY),
    ];

    it.each([
      ["an object", SAMPLE],
      ["an empty object", {}],
      ["an object with a length", { length: 2 }],
      ["an object with the fields of a series", { data: [1], dataType: "float32" }],
      ["an object with the fields of a frame", { keys: [1], series: [] }],
    ])("should write %s as one sample", async (_, sample) => {
      expect(await samples(sample)).toEqual([sample]);
    });

    it("should write a list as one sample for each item", async () => {
      expect(await samples([SAMPLE, {}])).toEqual([SAMPLE, {}]);
      expect(await samples([])).toEqual([]);
    });

    it("should write a list inside a list as one sample", async () => {
      expect(await samples([[1, 2]])).toEqual([[1, 2]]);
    });

    it("should write the samples of a series", async () => {
      expect(await samples(new Series([SAMPLE, {}]))).toEqual([SAMPLE, {}]);
    });

    it("should refuse a frame", async () => {
      const frame = new Frame([KEY], [new Series([SAMPLE])]);
      await expect(adapt(KEY, frame as unknown as CrudeSamples)).rejects.toThrow(
        "cannot write a Frame as the samples of the json channel state",
      );
    });

    it("should refuse an object for a channel that is not json", async () => {
      const res = adapt(FLOAT_KEY, SAMPLE);
      await expect(res).rejects.toThrow(ValidationError);
      await expect(res).rejects.toThrow(
        "cannot write an object as the samples of the float32 channel pressure",
      );
    });
  });

  it("should write back an object that latest or at returns", async () => {
    const read = new Frame([KEY], [new Series([{ a: 1 }, SAMPLE])]);
    const latest = read.latest() as Record<string, CrudeSeries>;
    expect([...(await adapter.adapt(latest)).get(KEY)]).toEqual([SAMPLE]);
    expect([...(await adapter.adapt(read.at(0, true))).get(KEY)]).toEqual([{ a: 1 }]);
  });

  it.each([[[1, 2]], [[]]])(
    "should write back the array %j that at returns when it is wrapped in a list",
    async (sample) => {
      const read = new Frame([KEY], [new Series([sample])]);
      const value = read.at(0, true)[KEY];
      expect(value).toEqual(sample);
      for (const [, adapt] of FORMS)
        expect([...(await adapt(KEY, [value])).get(KEY)]).toEqual([sample]);
    },
  );

  it("should write a null value as one sample", async () => {
    const value = { [KEY]: null } as unknown as Record<string, CrudeSeries>;
    const listed = { [KEY]: [null] };
    const res = (await adapter.adapt(value)).get(KEY);
    expect(res.length).toEqual(1);
    expect([...res]).toEqual([...(await adapter.adapt(listed)).get(KEY)]);
  });
});

describe("ReadFrameAdapter", () => {
  let timeCh: channel.Channel;
  let dataCh: channel.Channel;
  let extraCh: channel.Channel;
  let adapter: ReadAdapter;

  beforeAll(async () => {
    [timeCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      },
    ]);
    [dataCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.FLOAT32,
        index: timeCh.key,
      },
    ]);
    [extraCh] = await createOldChannels(client, [
      {
        name: id.create(),
        dataType: DataType.FLOAT64,
        index: timeCh.key,
      },
    ]);

    adapter = await ReadAdapter.open(retrieveChannels, [timeCh.key, dataCh.key]);
  });

  describe("adapt", () => {
    describe("with keys (no conversion)", () => {
      describe("hot path - exact channel match", () => {
        it("should return frame unchanged when all channels match", () => {
          // HOT PATH: Frame has exactly the channels registered with adapter
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [dataCh.key]: new Series([1.5]),
          });

          const result = adapter.adapt(inputFrame);

          // Frame should be returned unchanged (zero allocations)
          expect(result).toBe(inputFrame); // Same object reference
          expect(result.columns).toHaveLength(2);
          expect(result.has(timeCh.key)).toBe(true);
          expect(result.has(dataCh.key)).toBe(true);
          expect(result.get(timeCh.key).at(0)).toEqual(ts);
          expect(result.get(dataCh.key).at(0)).toEqual(1.5);
        });

        it("should preserve series data types in hot path", () => {
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series({ data: [ts], dataType: DataType.TIMESTAMP }),
            [dataCh.key]: new Series({ data: [1.5], dataType: DataType.FLOAT32 }),
          });

          const result = adapter.adapt(inputFrame);

          expect(result.get(timeCh.key).dataType).toEqual(DataType.TIMESTAMP);
          expect(result.get(dataCh.key).dataType).toEqual(DataType.FLOAT32);
        });
      });

      describe("cold path - filtering needed", () => {
        it("should filter out extra channels in key mode", () => {
          // COLD PATH: Frame has extra channels not in adapter
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [dataCh.key]: new Series([1.5]),
            [extraCh.key]: new Series([999.0]), // Extra channel
          });

          const result = adapter.adapt(inputFrame);

          // Should filter out extraCh
          expect(result).not.toBe(inputFrame); // Different object (filtered)
          expect(result.columns).toHaveLength(2);
          expect(result.has(timeCh.key)).toBe(true);
          expect(result.has(dataCh.key)).toBe(true);
          expect(result.has(extraCh.key)).toBe(false);
        });

        it("should handle partial matches in key mode", () => {
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [extraCh.key]: new Series([999.0]),
          });

          const result = adapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(1);
          expect(result.has(timeCh.key)).toBe(true);
          expect(result.has(extraCh.key)).toBe(false);
        });

        it("should return empty frame when no channels match in key mode", () => {
          const inputFrame = new Frame({
            [extraCh.key]: new Series([999.0]),
          });

          const result = adapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(0);
          expect(result.series).toHaveLength(0);
        });
      });
    });

    describe("with names (conversion)", () => {
      let nameAdapter: ReadAdapter;

      beforeAll(async () => {
        nameAdapter = await ReadAdapter.open(retrieveChannels, [
          timeCh.name,
          dataCh.name,
        ]);
      });

      describe("hot path - exact match, only convert", () => {
        it("should convert channel keys to names when all channels match", () => {
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [dataCh.key]: new Series([2.5]),
          });

          const result = nameAdapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(2);
          expect(result.has(timeCh.name)).toBe(true);
          expect(result.has(dataCh.name)).toBe(true);
          expect(result.get(timeCh.name).at(0)).toEqual(ts);
          expect(result.get(dataCh.name).at(0)).toEqual(2.5);
        });

        it("should handle multiple values in hot path", () => {
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts, ts + 1000n]),
            [dataCh.key]: new Series([1.0, 2.0]),
          });

          const result = nameAdapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(2);
          expect(result.get(timeCh.name)).toHaveLength(2);
          expect(result.get(dataCh.name)).toHaveLength(2);
          expect(result.get(timeCh.name).at(0)).toEqual(ts);
          expect(result.get(timeCh.name).at(1)).toEqual(ts + 1000n);
          expect(result.get(dataCh.name).at(0)).toEqual(1.0);
          expect(result.get(dataCh.name).at(1)).toEqual(2.0);
        });

        it("should preserve data types during name conversion", () => {
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series({ data: [ts], dataType: DataType.TIMESTAMP }),
            [dataCh.key]: new Series({ data: [3.5], dataType: DataType.FLOAT32 }),
          });

          const result = nameAdapter.adapt(inputFrame);

          expect(result.get(timeCh.name).dataType).toEqual(DataType.TIMESTAMP);
          expect(result.get(dataCh.name).dataType).toEqual(DataType.FLOAT32);
        });
      });

      describe("cold path - filter and convert", () => {
        it("should filter out extra channels while converting", async () => {
          // COLD PATH: Frame has extra channels that need filtering
          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [dataCh.key]: new Series([1.5]),
            [extraCh.key]: new Series([999.0]), // Extra channel
          });

          const result = nameAdapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(2);
          expect(result.has(timeCh.name)).toBe(true);
          expect(result.has(dataCh.name)).toBe(true);
          expect(result.has(extraCh.key)).toBe(false);
        });

        it("should handle partial matches while converting", async () => {
          const filterAdapter = await ReadAdapter.open(retrieveChannels, [timeCh.name]);

          const ts = TimeStamp.now().valueOf();
          const inputFrame = new Frame({
            [timeCh.key]: new Series([ts]),
            [extraCh.key]: new Series([999.0]),
          });

          const result = filterAdapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(1);
          expect(result.has(timeCh.name)).toBe(true);
          expect(result.has(extraCh.key)).toBe(false);
          expect(result.get(timeCh.name).at(0)).toEqual(ts);
        });

        it("should return empty frame when no channels match", async () => {
          const filterAdapter = await ReadAdapter.open(retrieveChannels, [timeCh.name]);

          const inputFrame = new Frame({
            [extraCh.key]: new Series([999.0]),
          });

          const result = filterAdapter.adapt(inputFrame);

          expect(result.columns).toHaveLength(0);
          expect(result.series).toHaveLength(0);
        });
      });
    });

    describe("edge cases", () => {
      it("should handle empty frames", () => {
        const inputFrame = new Frame({});

        const result = adapter.adapt(inputFrame);

        expect(result.columns).toHaveLength(0);
        expect(result.series).toHaveLength(0);
      });

      it("should handle frames with empty series", () => {
        const inputFrame = new Frame({
          [timeCh.key]: new Series({ data: [], dataType: DataType.TIMESTAMP }),
          [dataCh.key]: new Series({ data: [], dataType: DataType.FLOAT32 }),
        });

        const result = adapter.adapt(inputFrame);

        expect(result.columns).toHaveLength(2);
        expect(result.get(timeCh.key)).toHaveLength(0);
        expect(result.get(dataCh.key)).toHaveLength(0);
      });
    });

    describe("data integrity", () => {
      it("should preserve series values across multiple data types", async () => {
        const [int64Ch] = await createOldChannels(client, [
          {
            name: id.create(),
            dataType: DataType.INT64,
            index: timeCh.key,
          },
        ]);

        const testAdapter = await ReadAdapter.open(retrieveChannels, [
          timeCh.key,
          dataCh.key,
          int64Ch.key,
        ]);

        const ts = TimeStamp.now().valueOf();
        const inputFrame = new Frame({
          [timeCh.key]: new Series([ts, ts + 1000n]),
          [dataCh.key]: new Series([1.5, 2.5]),
          [int64Ch.key]: new Series([100n, 200n]),
        });

        const result = testAdapter.adapt(inputFrame);

        expect(result.get(timeCh.key).at(0)).toEqual(ts);
        expect(result.get(timeCh.key).at(1)).toEqual(ts + 1000n);
        expect(result.get(dataCh.key).at(0)).toEqual(1.5);
        expect(result.get(dataCh.key).at(1)).toEqual(2.5);
        expect(result.get(int64Ch.key).at(0)).toEqual(100n);
        expect(result.get(int64Ch.key).at(1)).toEqual(200n);
      });

      it("should preserve series lengths after filtering", () => {
        const ts = TimeStamp.now().valueOf();
        const inputFrame = new Frame({
          [timeCh.key]: new Series([ts, ts + 1000n, ts + 2000n]),
          [dataCh.key]: new Series([1.0, 2.0, 3.0]),
          [extraCh.key]: new Series([999.0, 888.0, 777.0]),
        });

        const result = adapter.adapt(inputFrame);

        expect(result.get(timeCh.key)).toHaveLength(3);
        expect(result.get(dataCh.key)).toHaveLength(3);
      });

      it("should preserve series order", () => {
        const ts = TimeStamp.now().valueOf();
        const inputFrame = new Frame(
          [dataCh.key, timeCh.key],
          [new Series([1.0, 2.0, 3.0]), new Series([ts, ts + 1000n, ts + 2000n])],
        );

        const result = adapter.adapt(inputFrame);

        expect(result.columns[0]).toEqual(dataCh.key);
        expect(result.columns[1]).toEqual(timeCh.key);
      });
    });

    describe("state management", () => {
      it("should handle multiple sequential updates correctly", async () => {
        const newAdapter = await ReadAdapter.open(retrieveChannels, [timeCh.name]);

        const ts = TimeStamp.now().valueOf();
        const inputFrame = new Frame({
          [timeCh.key]: new Series([ts]),
          [dataCh.key]: new Series([1.5]),
        });

        let result = newAdapter.adapt(inputFrame);
        expect(result.columns).toHaveLength(1);
        expect(result.has(timeCh.name)).toBe(true);
        expect(result.has(dataCh.name)).toBe(false);

        await newAdapter.update([timeCh.name, dataCh.name]);

        result = newAdapter.adapt(inputFrame);
        expect(result.columns).toHaveLength(2);
        expect(result.has(timeCh.name)).toBe(true);
        expect(result.has(dataCh.name)).toBe(true);
      });
    });

    describe("codec integration", () => {
      it("should update codec when channels change", async () => {
        const codecAdapter = await ReadAdapter.open(retrieveChannels, [timeCh.key]);
        expect(codecAdapter.keys).toHaveLength(1);
        await codecAdapter.update([timeCh.key, dataCh.key]);
        expect(codecAdapter.keys).toHaveLength(2);
      });
    });
  });

  describe("update", () => {
    itReportsUpdates({
      adapter: () => adapter,
      timeCh: () => timeCh,
      dataCh: () => dataCh,
    });

    it("should throw a NotFoundError when updating with a key that does not exist", async () => {
      const update = adapter.update([timeCh.key, 999999]);
      await expect(update).rejects.toThrow(NotFoundError);
      await expect(update).rejects.toThrow("channels not found matching [999999]");
    });

    it("should throw a NotFoundError when updating with a name that does not exist", async () => {
      const name = id.create();
      const update = adapter.update([timeCh.name, name]);
      await expect(update).rejects.toThrow(NotFoundError);
      await expect(update).rejects.toThrow(`${name} does not exist`);
    });
  });
});

describe("ReadAdapter", () => {
  it("should key frames by key when the first lookup is a key", async () => {
    const { ch, path } = await createInFolder();
    const adapter = await ReadAdapter.open(retrieveChannels, [ch.key, path]);
    const series = new Series(new Float32Array([1]));
    expect(adapter.adapt(new Frame([ch.key], [series])).columns).toEqual([ch.key]);
  });

  it("should key frames by the path that the reader opened with", async () => {
    const { ch, path } = await createInFolder();
    const adapter = await ReadAdapter.open(retrieveChannels, [path]);
    const series = new Series(new Float32Array([1]));
    expect(adapter.adapt(new Frame([ch.key], [series])).columns).toEqual([path]);
  });

  describe("update", () => {
    const payload = {
      key: 1,
      name: "a",
      dataType: DataType.FLOAT32,
    } as channel.Payload;
    const retrieve: ChannelRetriever = async () => [payload];
    const series = new Series(new Float32Array([1]));

    it("should key frames by name after an update from keys to names", async () => {
      const adapter = await ReadAdapter.open(retrieve, [1]);
      await adapter.update(["a"]);
      expect(adapter.adapt(new Frame([1], [series])).columns).toEqual(["a"]);
    });

    it("should key frames by key after an update from names to keys", async () => {
      const adapter = await ReadAdapter.open(retrieve, ["a"]);
      await adapter.update([1]);
      expect(adapter.adapt(new Frame([1], [series])).columns).toEqual([1]);
    });
  });
});
