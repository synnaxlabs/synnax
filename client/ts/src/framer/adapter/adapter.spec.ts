// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeSeries,
  DataType,
  id,
  MultiSeries,
  Series,
  TimeStamp,
} from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import { channel } from "@/channel";
import {
  type ChannelRetriever,
  type CrudeSamples,
  ReadAdapter,
  type UnitParams,
  WriteAdapter,
} from "@/framer/adapter";
import { Frame, NotFoundError, ValidationError } from "@/index";
import { createTestClient, newStoredChannel } from "@/testutil";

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
    const newCh = await newStoredChannel(client, DataType.FLOAT32);
    const hasChanged = await adapter().update([timeCh().key, dataCh().key, newCh.key]);
    expect(hasChanged).toBe(true);
  });

  it("should return true when removing a channel", async () => {
    const hasChanged = await adapter().update([timeCh().key]);
    expect(hasChanged).toBe(true);
  });

  it("should return true when replacing channels", async () => {
    const newCh = await newStoredChannel(client, DataType.FLOAT32);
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
    timeCh = await newStoredChannel(client, DataType.TIMESTAMP);
    dataCh = await newStoredChannel(client, DataType.FLOAT32);

    adapter = await WriteAdapter.open(retrieveChannels, [timeCh.key, dataCh.key]);
  });

  // Each form writes ts to the time channel and 1 to the data channel.
  it.each<[string, (ts: bigint) => Promise<Frame>]>([
    [
      "a record of keys",
      async (ts) => await adapter.adapt({ [timeCh.key]: ts, [dataCh.key]: 1 }),
    ],
    [
      "a record of names",
      async (ts) => await adapter.adapt({ [timeCh.name]: ts, [dataCh.name]: 1 }),
    ],
    [
      "a list of names and a list of series",
      async (ts) =>
        await adapter.adapt(
          [timeCh.name, dataCh.name],
          [new Series(ts), new Series(1)],
        ),
    ],
    [
      "a frame keyed by name",
      async (ts) =>
        await adapter.adapt(
          new Frame({ [timeCh.name]: new Series(ts), [dataCh.name]: new Series(1) }),
        ),
    ],
    [
      "a frame keyed by key",
      async (ts) =>
        await adapter.adapt(
          new Frame({ [timeCh.key]: new Series(ts), [dataCh.key]: new Series(1) }),
        ),
    ],
  ])("should adapt %s", async (_, write) => {
    const ts = TimeStamp.now().valueOf();
    const res = await write(ts);
    expect(res.columns).toEqual([timeCh.key, dataCh.key]);
    expect(res.series.map((s) => [...s])).toEqual([[ts], [1]]);
  });

  it.each<[string, () => Promise<Frame>]>([
    ["a name", async () => await adapter.adapt(dataCh.name, new Series(1))],
    ["a map", async () => await adapter.adapt(new Map([[dataCh.key, new Series(1)]]))],
  ])("should adapt one series given with %s", async (_, write) => {
    const res = await write();
    expect(res.columns).toEqual([dataCh.key]);
    expect(res.series.map((s) => [...s])).toEqual([[1]]);
  });

  it("should read a name pattern as an exact channel name", async () => {
    const pattern = `(${timeCh.name}|${dataCh.name})`;
    const adapt = adapter.adapt(pattern, new Series(1));
    await expect(adapt).rejects.toThrow(NotFoundError);
    await expect(adapt).rejects.toThrow(`${pattern} does not exist`);
  });

  it("should refuse a different number of series than channels", async () => {
    await expect(adapter.adapt([dataCh.key], [1, 2, 3])).rejects.toThrow(
      "Received 1 channels but 3 series.",
    );
    await expect(adapter.adapt([dataCh.key, timeCh.key], [[1]])).rejects.toThrow(
      "Received 2 channels but 1 series.",
    );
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

  it.each([
    ["a list of values", [{ dog: "blue" }]],
    ["a series", new Series([{ dog: "blue" }])],
  ])("should adapt a name and %s for a json channel", async (_, data) => {
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.JSON,
      virtual: true,
    });
    const adapter = await WriteAdapter.open(retrieveChannels, [ch.key]);
    const res = await adapter.adapt(ch.name, data);
    expect(res.columns).toEqual([ch.key]);
    expect(res.series.map((s) => [...s])).toEqual([[{ dog: "blue" }]]);
  });

  it("should correctly adapt a numeric value to a BigInt keyed by key", async () => {
    const bigIntCh = await client.channels.create({
      name: id.create(),
      dataType: DataType.INT64,
      virtual: true,
    });
    const adapter = await WriteAdapter.open(retrieveChannels, [bigIntCh.key]);
    const res = await adapter.adapt({ [bigIntCh.key]: 12 });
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

    it("should write the samples of each part of a MultiSeries", async () => {
      const parts = new MultiSeries([new Series([SAMPLE]), new Series([{}, SAMPLE])]);
      expect(await samples(parts)).toEqual([SAMPLE, {}, SAMPLE]);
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

describe("the unit of a write", () => {
  const create = (key: channel.Key, name: string, unit: string): channel.Payload =>
    channel.payloadZ.parse({ key, name, dataType: "float64", virtual: true, unit });
  const P1 = create(1, "p1", "psi");
  const BARE = create(2, "bare", "");
  const V1 = create(3, "v1", "V");
  const open = async (
    unit?: UnitParams,
    channels: channel.Payload[] = [P1],
  ): Promise<WriteAdapter> => {
    const found = new Map<channel.Lookup, channel.Payload>();
    channels.forEach((ch) => found.set(ch.key, ch).set(ch.name, ch));
    const adapter = await WriteAdapter.open(
      async (lookups) => lookups.map((l) => found.get(l)!),
      channels.map(({ key }) => key),
    );
    if (unit != null) await adapter.adaptUnits(unit);
    return adapter;
  };
  const seriesIn = (unit: string, targetUnit?: string): Series =>
    new Series({ data: new Float64Array([2.5]), unit, targetUnit });
  const KPA = seriesIn("kPa");
  const MIXED = [seriesIn("V"), seriesIn("psi")];

  // Each form writes one series in kPa to the channel in psi.
  it.each<[string, (adapter: WriteAdapter) => Promise<Frame>]>([
    ["one channel", async (adapter) => await adapter.adapt("p1", KPA)],
    ["a list", async (adapter) => await adapter.adapt(["p1"], [KPA])],
    ["a record", async (adapter) => await adapter.adapt({ p1: KPA })],
    ["a MultiSeries", async (a) => await a.adapt({ p1: new MultiSeries([KPA, KPA]) })],
    ["a frame keyed by key", async (a) => await a.adapt(new Frame([1], [KPA]))],
    ["a frame keyed by name", async (a) => await a.adapt(new Frame(["p1"], [KPA]))],
  ])("should refuse %s in another unit than the channel", async (_, write) => {
    const refused = write(await open());
    await expect(refused).rejects.toThrow(ValidationError);
    await expect(refused).rejects.toThrow(
      'the samples are in kPa and channel p1 is in psi: pass unit: "kPa"',
    );
    expect((await write(await open("kPa"))).get(1).at(0, true)).toEqual(2.5);
  });

  it("should name the channel to give a unit when the writer holds several", async () => {
    const adapter = await open(undefined, [P1, V1]);
    await expect(adapter.adapt({ p1: KPA, v1: seriesIn("V") })).rejects.toThrow(
      'pass unit: {"p1":"kPa"}',
    );
  });

  it.each<[string, channel.Payload, UnitParams | undefined]>([
    ["a channel in one of them", P1, undefined],
    ["a channel with no unit", BARE, undefined],
    ["a writer that names a unit", P1, "V"],
  ])("should refuse samples in two units for %s", async (_, ch, unit) => {
    const adapter = await open(unit, [ch]);
    for (const data of [
      { [ch.key]: new MultiSeries(MIXED) },
      new Frame([ch.key, ch.key], MIXED),
    ])
      await expect(adapter.adapt(data)).rejects.toThrow(
        "one channel of a write cannot hold samples in several units: V, psi",
      );
  });

  it.each<[string, channel.Payload, CrudeSamples]>([
    ["a series in the unit of its channel", P1, seriesIn("psi")],
    ["a series with no unit", P1, [2.5]],
    ["a series in a unit to a channel with none", BARE, KPA],
    [
      "samples that did not convert to the unit that a read asked for",
      V1,
      new MultiSeries([seriesIn("V", "psi"), seriesIn("V", "psi")]),
    ],
  ])("should write %s", async (_, ch, data) => {
    const frame = await (await open(undefined, [ch])).adapt(ch.key, data);
    expect(frame.get(ch.key).at(0, true)).toEqual(2.5);
  });
});

describe("ReadFrameAdapter", () => {
  let timeCh: channel.Channel;
  let dataCh: channel.Channel;
  let adapter: ReadAdapter;

  beforeAll(async () => {
    timeCh = await newStoredChannel(client, DataType.TIMESTAMP);
    dataCh = await newStoredChannel(client, DataType.FLOAT32);
    adapter = await ReadAdapter.open(retrieveChannels, [timeCh.key, dataCh.key]);
  });

  describe.each(["key", "name"] as const)("adapt for a reader opened by %s", (by) => {
    const SERIES = {
      time: new Series({ data: [1n, 2n, 3n], dataType: DataType.TIMESTAMP }),
      data: new Series({ data: [1.5, 2.5], dataType: DataType.FLOAT32 }),
      int: new Series({ data: [100n, 200n], dataType: DataType.INT64 }),
      empty: new Series({ data: [], dataType: DataType.FLOAT32 }),
      // The reader does not open on this channel.
      extra: new Series({ data: [999, 888], dataType: DataType.FLOAT64 }),
    };
    type Column = keyof typeof SERIES;
    let channels: Record<Column, channel.Channel>;
    let reader: ReadAdapter;

    const open = async (...columns: Column[]): Promise<ReadAdapter> =>
      await ReadAdapter.open(
        retrieveChannels,
        columns.map((c) => channels[c][by]),
      );
    const frameOf = (...columns: Column[]): Frame =>
      new Frame(
        columns.map((c) => channels[c].key),
        columns.map((c) => SERIES[c]),
      );
    const expectColumns = (frame: Frame, ...columns: Column[]): void => {
      expect(frame.columns).toEqual(columns.map((c) => channels[c][by]));
      expect(frame.series.map((s) => [s.dataType.toString(), ...s])).toEqual(
        columns.map((c) => [SERIES[c].dataType.toString(), ...SERIES[c]]),
      );
    };

    beforeAll(async () => {
      channels = {
        time: timeCh,
        data: dataCh,
        int: await newStoredChannel(client, DataType.INT64),
        empty: await newStoredChannel(client, DataType.FLOAT32),
        extra: await newStoredChannel(client, DataType.FLOAT64),
      };
      reader = await open("time", "data", "int", "empty");
    });

    it.each<[string, Column[], Column[]]>([
      [
        "every column of the reader",
        ["time", "data", "int", "empty"],
        ["time", "data", "int", "empty"],
      ],
      ["the order of the columns", ["int", "data", "time"], ["int", "data", "time"]],
      ["a column with no samples", ["empty"], ["empty"]],
      ["no other column", ["time", "extra", "data"], ["time", "data"]],
      ["the one column that matches", ["time", "extra"], ["time"]],
      ["nothing when no column matches", ["extra"], []],
      ["nothing of an empty frame", [], []],
    ])("should keep %s", async (_, columns, kept) => {
      expectColumns(await reader.adapt(frameOf(...columns)), ...kept);
    });

    it("should keep the columns of the last update", async () => {
      const updated = await open("time");
      expectColumns(await updated.adapt(frameOf("time", "data")), "time");
      await updated.update([timeCh[by], dataCh[by]]);
      expect([...updated.keys]).toEqual([timeCh.key, dataCh.key]);
      expectColumns(await updated.adapt(frameOf("time", "data")), "time", "data");
    });
  });

  it("should return the same frame when it keeps every column by key", async () => {
    const frame = new Frame(
      [timeCh.key, dataCh.key],
      [new Series([1n]), new Series([1])],
    );
    expect(await adapter.adapt(frame)).toBe(frame);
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
    const frame = await adapter.adapt(new Frame([ch.key], [series]));
    expect(frame.columns).toEqual([ch.key]);
  });

  it("should key frames by the path that the reader opened with", async () => {
    const { ch, path } = await createInFolder();
    const adapter = await ReadAdapter.open(retrieveChannels, [path]);
    const series = new Series(new Float32Array([1]));
    const frame = await adapter.adapt(new Frame([ch.key], [series]));
    expect(frame.columns).toEqual([path]);
  });

  it("should learn a unit that a writer added after the open", async () => {
    const ch = {
      key: 1,
      name: "a",
      dataType: DataType.FLOAT64,
      unit: "psi",
      unitKey: 9,
    };
    const units: Record<channel.UnitKey, string> = { 9: "psi" };
    const adapter = await ReadAdapter.open(
      async () => [{ ...ch, units: { ...units } } as channel.Payload],
      [1],
    );
    units[40_000] = "bar";
    const added = new Series({ data: new Float64Array([1]), unitKey: 40_000 });
    const frame = await adapter.adapt(new Frame([1], [added]));
    expect(frame.series[0].unit).toEqual("bar");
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
      const frame = await adapter.adapt(new Frame([1], [series]));
      expect(frame.columns).toEqual(["a"]);
    });

    it("should key frames by key after an update from names to keys", async () => {
      const adapter = await ReadAdapter.open(retrieve, ["a"]);
      await adapter.update([1]);
      const frame = await adapter.adapt(new Frame([1], [series]));
      expect(frame.columns).toEqual([1]);
    });
  });
});
