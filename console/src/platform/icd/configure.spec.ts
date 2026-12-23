// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd } from "@synnaxlabs/client";
import { createOldChannels, createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const client = createTestClient();

/**
 * @returns a message of fields of one type, as a source reads it. Each field is named
 * by a key of channels and bound to its value.
 * @param time - The name of a timestamp field to read as the time field.
 * @param field - The settings of each other field, such as its type.
 * @param timestamps - The names of the other timestamp fields.
 */
const createBound = (
  channels: Record<string, number>,
  time?: string,
  field: Record<string, unknown> = { type: "float" },
  timestamps: string[] = [],
) => {
  const fields = Object.keys(channels).map((name) =>
    icd.jsonFieldZ.parse({
      key: uuid.create(),
      name,
      pointer: `/${name}`,
      ...(name === time || timestamps.includes(name)
        ? { type: "timestamp", timeFormat: "unix_ms" }
        : field),
    }),
  );
  const message: icd.Message = {
    key: uuid.create(),
    name: "Status",
    payload: { format: "json", fields },
    replies: [],
  };
  const bindings: icd.ReadBinding[] = fields.map(({ key, name }) => ({
    field: key,
    channel: channels[name],
  }));
  const read: icd.ReadMessage = {
    message: message.key,
    time: fields.find(({ name }) => name === time)?.key,
    bindings,
  };
  return {
    source: { icd: uuid.create(), disabled: false, messages: [read] },
    read: 0,
    message,
    fields,
  };
};

const createIndex = async (name: string) =>
  (
    await createOldChannels(client, [{ name, dataType: "timestamp", isIndex: true }])
  )[0];

/** @returns a function that creates a float channel stored on the index. */
const createStoredOn =
  (index: channel.Channel, prefix: string) => async (name: string) =>
    (
      await createOldChannels(client, [
        {
          name: `${prefix}_${name}`,
          dataType: "float64",
          index: index.key,
        },
      ])
    )[0];

const retrieveBindings = async ({ bindings }: { bindings: icd.ReadBinding[] }) =>
  await Promise.all(
    bindings.map(async ({ channel }) => await client.channels.retrieve(channel)),
  );

interface Kind {
  /** The name of the timestamp field that the kind reads as its index, if any. */
  index?: string;
  /** The names of its float fields. The match rule needs the first one. */
  fields: string[];
  /** The channel of each field by name. A field with none gets a new one. */
  channels?: Record<string, number>;
}

/** @returns a message for each kind, as one source reads them. */
const createKinds = (kinds: Kind[]) => {
  const source = {
    icd: uuid.create(),
    disabled: false,
    messages: [] as icd.ReadMessage[],
  };
  return kinds.map(({ index, fields: names, channels = {} }, read) => {
    const indexField =
      index == null
        ? undefined
        : icd.jsonFieldZ.parse({
            key: uuid.create(),
            name: index,
            pointer: `/${index}`,
            type: "timestamp",
            timeFormat: "unix_ms",
          });
    const fields = [
      ...(indexField == null ? [] : [indexField]),
      ...names.map((name) =>
        icd.jsonFieldZ.parse({
          key: uuid.create(),
          name,
          pointer: `/${name}`,
          type: "float",
        }),
      ),
    ];
    const message: icd.Message = {
      key: uuid.create(),
      name: names[0],
      payload: {
        format: "json",
        match: { type: "present", pointer: `/${names[0]}` },
        fields,
      },
      replies: [],
    };
    source.messages.push({
      message: message.key,
      time: indexField?.key,
      bindings: fields.map(({ key, name }) => ({
        field: key,
        channel: channels[name] ?? 0,
        dataType: "",
      })),
    });
    return {
      source,
      read,
      message,
      fields: ICD.readFields<ICD.Field>(fields, source.messages[read]),
    };
  });
};

/** Plans one message with what the Core holds, as a deploy does. */
const planMessage = async (
  bound: ICD.BoundMessage<ICD.ReadSource>,
  prefix: string,
  props?: Task.ReadChannelProps,
  written: ReadonlySet<channel.Key> = new Set(),
): Promise<ICD.MessagePlan> => {
  const [plan] = await Task.planChannels(client, (planner) =>
    ICD.planMessages(
      planner,
      [bound],
      new Set(written),
      () => prefix,
      () => props,
    ),
  );
  return plan;
};

/**
 * Plans and then applies every message of bound with one planner, as a deploy does.
 *
 * @returns the names of the channels of each message, in binding order.
 */
const deployKinds = async (
  prefix: string,
  bound: ICD.BoundMessage<ICD.ReadSource>[],
): Promise<string[][]> => {
  const plans = await Task.planChannels(client, (planner) =>
    ICD.planMessages(
      planner,
      bound,
      ICD.writtenChannels(bound.map(({ source }) => source)),
      () => prefix,
      () => undefined,
    ),
  );
  for (const [i, b] of bound.entries()) await ICD.applyMessage(client, b, plans[i]);
  return await Promise.all(
    bound.map(async ({ source, read }) =>
      (await retrieveBindings(source.messages[read])).map(({ name }) => name),
    ),
  );
};

/** @returns a source that reads every field of message, with no channels yet. */
const createSource = (message: icd.Message) => ({
  icd: uuid.create(),
  disabled: false,
  messages: [
    {
      message: message.key,
      bindings: message.payload.fields.map(({ key }) => ({
        field: key,
        channel: 0,
        dataType: "",
      })),
    },
  ],
});

/** Binds, plans, and applies the one message that source reads, as a deploy does. */
const deployMessage = async (
  message: icd.Message,
  prefix: string,
  props?: Task.ReadChannelProps,
) => {
  const source = createSource(message);
  const bound = ICD.boundMessage(new Map([[source.icd, [message]]]), source, 0, "src");
  await ICD.applyMessage(client, bound, await planMessage(bound, prefix, props));
  return await retrieveBindings(source.messages[0]);
};

const describeChannel = ({ name, dataType }: channel.Channel) => ({
  name,
  dataType: dataType.toString(),
});

describe("boundMessage", () => {
  it("should refuse a message that its ICD does not hold", () => {
    const message: icd.Message = {
      key: uuid.create(),
      name: "Status",
      payload: { format: "json", fields: [] },
      replies: [],
    };
    const source = createSource(message);
    expect(() => ICD.boundMessage(new Map(), source, 0, "plant/temp")).toThrow(
      "The message of plant/temp is missing",
    );
  });

  describe("a text message", () => {
    const createMessage = (): icd.Message => ({
      key: uuid.create(),
      name: "Line",
      payload: icd.textPayloadZ.parse({
        format: "text",
        fields: ["level", "flow"].map((name, i) =>
          icd.textFieldZ.parse({
            key: uuid.create(),
            name,
            encoding: "delimited",
            position: i + 1,
          }),
        ),
      }),
      replies: [],
    });

    it("should give each field a new float64 channel", async () => {
      const prefix = uniqueName("src");
      const channels = await deployMessage(createMessage(), prefix);
      expect(channels.map(describeChannel)).toEqual([
        { name: `${prefix}_level`, dataType: "float64" },
        { name: `${prefix}_flow`, dataType: "float64" },
      ]);
    });

    it("should keep the channel that the device stores for a field", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const [old] = await createOldChannels(client, [
        {
          name: `${prefix}_old`,
          dataType: "float64",
          index: index.key,
        },
      ]);
      const message = createMessage();
      const [level] = message.payload.fields;
      const props = { index: index.key, channels: { [level.key]: old.key } };
      const [ch] = await deployMessage(message, prefix, props);
      expect(ch.key).toBe(old.key);
    });
  });

  describe("a binary message", () => {
    it("should give each field a new channel of its kind", async () => {
      const prefix = uniqueName("src");
      const message: icd.Message = {
        key: uuid.create(),
        name: "Frame",
        payload: icd.binaryPayloadZ.parse({
          format: "binary",
          fields: [
            icd.binaryFieldZ.parse({
              key: uuid.create(),
              name: "valve",
              kind: "unsigned",
              startBit: 0,
              bitLength: 8,
            }),
            icd.binaryFieldZ.parse({
              key: uuid.create(),
              name: "speed",
              kind: "float",
              startBit: 8,
              bitLength: 32,
            }),
          ],
        }),
        replies: [],
      };
      const channels = await deployMessage(message, prefix);
      expect(channels.map(describeChannel)).toEqual([
        { name: `${prefix}_valve`, dataType: "uint64" },
        { name: `${prefix}_speed`, dataType: "float64" },
      ]);
    });
  });
});

describe("planMessage", () => {
  it("should plan a new channel for a field whose channel was deleted", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_old_time`);
    const [old] = await createOldChannels(client, [
      {
        name: `${prefix}_old`,
        dataType: "float64",
        index: index.key,
      },
    ]);
    await client.channels.delete(old.key);
    const bound = createBound({ temp: old.key });
    const plan = await planMessage(bound, prefix);
    expect(plan.fields[0].replaces).toBe(0);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).name).toBe(`${prefix}_temp`);
  });

  it("should give each field of a new message a channel with no index", async () => {
    const prefix = uniqueName("src");
    const bound = createBound({ temp: 0, ts: 0 }, "ts");
    const plan = await planMessage(bound, prefix);
    await ICD.applyMessage(client, bound, plan);
    const channels = await retrieveBindings(bound.source.messages[0]);
    expect(
      channels.map(({ name, isIndex, index, virtual }) => ({
        name,
        isIndex,
        index,
        virtual,
      })),
    ).toEqual([
      { name: `${prefix}_temp`, isIndex: false, index: 0, virtual: false },
      { name: `${prefix}_ts`, isIndex: false, index: 0, virtual: false },
    ]);
  });

  it("should give a new field a channel with no index beside channels on an old index", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const temp = await createStoredOn(index, prefix)("temp");
    const bound = createBound({ time: index.key, temp: temp.key, flow: 0 }, "time");
    const plan = await planMessage(bound, prefix, { channels: { "/temp": temp.key } });
    await ICD.applyMessage(client, bound, plan);
    const [time, kept, flow] = await retrieveBindings(bound.source.messages[0]);
    expect([time.key, kept.key]).toEqual([index.key, temp.key]);
    expect(flow.name).toBe(`${prefix}_flow`);
    expect(flow.index).toBe(0);
    expect(flow.virtual).toBe(false);
  });

  it("should plan a float64 channel for a scaled integer field", async () => {
    const bound = createBound({ count: 0 }, undefined, { type: "integer", scale: 0.5 });
    const plan = await planMessage(bound, uniqueName("src"));
    expect(plan.fields[0].dataType).toBe("float64");
  });

  it("should replace the integer channel of a field that gains a scale", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const [old] = await createOldChannels(client, [
      {
        name: `${prefix}_old`,
        dataType: "int64",
        index: index.key,
      },
    ]);
    const bound = createBound({ count: old.key }, undefined, {
      type: "integer",
      scale: 0.5,
    });
    const plan = await planMessage(bound, prefix);
    expect(plan.fields[0].replaces).toBe(old.key);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).dataType.toString()).toBe("float64");
  });

  it("should not reuse a stored integer channel for a scaled field", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const [old] = await createOldChannels(client, [
      {
        name: `${prefix}_old`,
        dataType: "int64",
        index: index.key,
      },
    ]);
    const bound = createBound({ count: 0 }, undefined, { type: "integer", offset: 4 });
    const props = { index: index.key, channels: { "/count": old.key } };
    const plan = await planMessage(bound, prefix, props);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(0);
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).dataType.toString()).toBe("float64");
  });

  it("should store a scaled field whose stored integer channel is virtual", async () => {
    const prefix = uniqueName("src");
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "int64",
      virtual: true,
    });
    const bound = createBound({ count: 0 }, undefined, { type: "integer", scale: 0.5 });
    const props = { index: 0, channels: { "/count": old.key } };
    const plan = await planMessage(bound, prefix, props);
    await ICD.applyMessage(client, bound, plan);
    const ch = await client.channels.retrieve(
      bound.source.messages[0].bindings[0].channel,
    );
    expect(ch.key).not.toBe(old.key);
    expect(ch.virtual).toBe(false);
    expect(ch.dataType.toString()).toBe("float64");
  });

  it("should drop an integer data type that the binding of a scaled field names", async () => {
    const bound = createBound({ count: 0 }, undefined, { type: "integer", scale: 0.5 });
    bound.source.messages[0].bindings[0].dataType = "int64";
    const plan = await planMessage(bound, uniqueName("src"));
    expect(plan.fields[0].dataType).toBe("float64");
    expect(plan.fields[0].binding.dataType).toBeUndefined();
  });

  it("should plan a new channel when the stored channel was deleted", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const [old] = await createOldChannels(client, [
      {
        name: `${prefix}_old`,
        dataType: "float64",
        index: index.key,
      },
    ]);
    await client.channels.delete(old.key);
    const bound = createBound({ temp: 0 });
    const props = { index: index.key, channels: { "/temp": old.key } };
    const plan = await planMessage(bound, prefix, props);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(0);
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).name).toBe(`${prefix}_temp`);
  });

  it("should keep its index and take back a stored channel that another message borrows", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const createStored = createStoredOn(index, prefix);
    const shared = await createStored("temp");
    const stored = await createStored("pressure");
    const onIndex = await createStored("flow");
    const bound = createBound(
      { time: index.key, temp: 0, pressure: 0, flow: onIndex.key },
      "time",
    );
    const props = {
      channels: { "/temp": shared.key, "/pressure": stored.key },
    };
    const plan = await planMessage(bound, prefix, props, new Set([shared.key]));
    await ICD.applyMessage(client, bound, plan);
    const [time, ...data] = await retrieveBindings(bound.source.messages[0]);
    expect(time.key).toBe(index.key);
    expect(data.map(({ index }) => index)).toEqual([index.key, index.key, index.key]);
    expect(data.map(({ key }) => key)).toEqual([shared.key, stored.key, onIndex.key]);
  });

  it("should leave the stored channels on an index that another message writes", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const createStored = createStoredOn(index, prefix);
    const shared = await createStored("temp");
    const stored = await createStored("pressure");
    const bound = createBound({ time: 0, temp: 0, pressure: 0 }, "time");
    const props = {
      channels: { "/temp": shared.key, "/pressure": stored.key },
    };
    const plan = await planMessage(bound, prefix, props, new Set([shared.key]));
    await ICD.applyMessage(client, bound, plan);
    const [time, ...data] = await retrieveBindings(bound.source.messages[0]);
    expect(time.isIndex).toBe(false);
    expect(data.map(({ index }) => index)).toEqual([0, 0]);
    expect(data.map(({ name }) => name)).toEqual([
      `${prefix}_temp_2`,
      `${prefix}_pressure_2`,
    ]);
  });

  it.each([
    ["after", 0],
    ["before", 1],
  ])(
    "should keep an old index with the message that binds it, planned %s the other",
    async (_, other) => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_ts`);
      const [rpm, code] = await Promise.all(
        ["rpm", "code"].map(createStoredOn(index, prefix)),
      );
      const kinds: Kind[] = [
        { fields: ["code"], channels: { code: code.key } },
        { index: "ts", fields: ["rpm"], channels: { ts: index.key, rpm: rpm.key } },
      ];
      if (other === 1) kinds.reverse();
      const bound = createKinds(kinds);
      await deployKinds(prefix, bound);
      const owner = bound[1 - other].source.messages[1 - other];
      expect(owner.bindings.map(({ channel }) => channel)).toEqual([
        index.key,
        rpm.key,
      ]);
      const [moved] = await retrieveBindings(bound[other].source.messages[other]);
      expect(moved.key).not.toBe(code.key);
      expect(moved.index).toBe(0);
      expect((await client.channels.retrieve(code.key)).name).toBe(`${prefix}_code`);
    },
  );

  it("should take back a stored channel with no index beside another written one", async () => {
    const prefix = uniqueName("src");
    const create = async (name: string) =>
      await client.channels.create({ name: `${prefix}_${name}`, dataType: "float64" });
    const [temp, other] = [await create("temp"), await create("other")];
    const bound = createBound({ temp: 0 });
    const plan = await planMessage(
      bound,
      prefix,
      { channels: { "/temp": temp.key } },
      new Set([other.key]),
    );
    expect(Object.values(ICD.keptChannels(plan))).toEqual([temp.key]);
  });

  it("should give a stored channel to only one of two messages that both store it", async () => {
    const prefix = uniqueName("src");
    const temp = await client.channels.create({
      name: `${prefix}_temp`,
      dataType: "float64",
    });
    const plans = await Task.planChannels(client, (planner) =>
      ICD.planMessages(
        planner,
        [createBound({ temp: 0 }), createBound({ temp: 0 })],
        new Set(),
        () => prefix,
        () => ({ channels: { "/temp": temp.key } }),
      ),
    );
    expect(plans.map((plan) => Object.values(ICD.keptChannels(plan)))).toEqual([
      [temp.key],
      [],
    ]);
  });

  it("should leave a stored virtual channel that another message writes", async () => {
    const prefix = uniqueName("src");
    const createVirtual = async (name: string) =>
      await client.channels.create({
        name: `${prefix}_${name}`,
        dataType: "string",
        virtual: true,
      });
    const own = await createVirtual("mode");
    const shared = await createVirtual("state");
    const bound = createBound({ mode: own.key, state: 0 }, undefined, {
      type: "string",
    });
    const plan = await planMessage(
      bound,
      prefix,
      { channels: { "/state": shared.key } },
      new Set([shared.key]),
    );
    await ICD.applyMessage(client, bound, plan);
    const [mode, state] = bound.source.messages[0].bindings.map(
      ({ channel }) => channel,
    );
    expect(mode).toBe(own.key);
    expect(state).not.toBe(0);
    expect(state).not.toBe(shared.key);
  });

  it("should leave the index of a stored channel that another message writes", async () => {
    const prefix = uniqueName("src");
    const index = await createIndex(`${prefix}_time`);
    const [temp] = await createOldChannels(client, [
      {
        name: `${prefix}_temp`,
        dataType: "float64",
        index: index.key,
      },
    ]);
    const bound = createBound({ flow: 0 });
    const plan = await planMessage(
      bound,
      prefix,
      { channels: { "/flow": temp.key } },
      new Set([temp.key]),
    );
    await ICD.applyMessage(client, bound, plan);
    const [{ channel }] = bound.source.messages[0].bindings;
    const flow = await client.channels.retrieve(channel);
    expect(flow.key).not.toBe(temp.key);
    expect(flow.index).toBe(0);
  });

  describe("a time field", () => {
    const createTimestamp = async (name: string, index: channel.Channel) =>
      (
        await createOldChannels(client, [
          { name, dataType: "timestamp", index: index.key },
        ])
      )[0];

    /** @returns the message that bound reads, with the fields that its read binds. */
    const rebind = (bound: ReturnType<typeof createBound>) =>
      ICD.boundMessage(
        new Map([[bound.source.icd, [bound.message]]]),
        bound.source,
        0,
        "src",
      );

    /** Plans and applies the message, and returns its read and its plan. */
    const deploy = async (
      bound: ICD.BoundMessage<ICD.ReadSource>,
      prefix: string,
      props?: Task.ReadChannelProps,
    ) => {
      const plan = await planMessage(bound, prefix, props);
      await ICD.applyMessage(client, bound, plan);
      return { read: bound.source.messages[0], plan };
    };

    it("should keep the data channel of a time field that a script wrote", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const stamp = await createTimestamp(`${prefix}_ts`, index);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound({ ts: stamp.key, temp: temp.key }, "ts");
      const { read, plan } = await deploy(bound, prefix);
      expect(read.time).toBe(bound.fields[0].key);
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        stamp.key,
        temp.key,
      ]);
      expect(plan.channels.creates).toEqual([]);
    });

    it("should keep the data channel of a field picked as the time field through a deploy", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const stamp = await createTimestamp(`${prefix}_t2`, index);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound(
        { t1: index.key, t2: stamp.key, temp: temp.key },
        "t1",
        undefined,
        ["t2"],
      );
      const [t1, t2] = bound.fields;
      bound.source.messages[0] = ICD.withTime(bound.source.messages[0], t2.key, true);
      const { read } = await deploy(rebind(bound), prefix, {
        channels: { "/temp": temp.key },
      });
      expect(read.time).toBe(t2.key);
      expect(read.bindings.map(({ field }) => field)).not.toContain(t1.key);
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        stamp.key,
        temp.key,
      ]);
    });

    it("should bind no channel for a time field picked in place of arrival time", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound({ ts: 0, temp: temp.key }, undefined, undefined, [
        "ts",
      ]);
      const [ts, tempField] = bound.fields;
      bound.source.messages[0] = ICD.withTime(bound.source.messages[0], ts.key, false);
      const { read, plan } = await deploy(rebind(bound), prefix, {
        channels: { "/temp": temp.key },
      });
      expect(read.time).toBe(ts.key);
      expect(read.bindings.map(({ field, channel }) => [field, channel])).toEqual([
        [tempField.key, temp.key],
      ]);
      expect(plan.channels.creates).toEqual([]);
    });

    it("should give no channel to a time field picked before the first other field", async () => {
      const prefix = uniqueName("src");
      const bound = createBound({ ts: 0, temp: 0 }, undefined, undefined, ["ts"]);
      const [ts, temp] = bound.fields;
      const { message } = bound.source.messages[0];
      const read = ICD.withTime({ message, bindings: [] }, ts.key, false);
      read.bindings.push({ field: temp.key, channel: 0 });
      bound.source.messages[0] = read;
      const { read: deployed, plan } = await deploy(rebind(bound), prefix);
      expect(deployed.time).toBe(ts.key);
      expect(deployed.bindings.map(({ field }) => field)).toEqual([temp.key]);
      expect(plan.channels.creates.map(({ name }) => name)).toEqual([`${prefix}_temp`]);
    });

    it("should give no channel to a time field with no binding", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound({ ts: 0, temp: temp.key }, "ts");
      const [ts] = bound.fields;
      const [, tempBinding] = bound.source.messages[0].bindings;
      bound.source.messages[0].bindings = [tempBinding];
      const { read } = await deploy(rebind(bound), prefix);
      expect(read.time).toBe(ts.key);
      expect(read.bindings).toEqual([{ field: tempBinding.field, channel: temp.key }]);
    });

    it("should store a text field that a time field with no binding times", async () => {
      const prefix = uniqueName("src");
      const bound = createBound({ ts: 0, mode: 0 }, "ts", { type: "string" });
      bound.source.messages[0].bindings.shift();
      const { read } = await deploy(rebind(bound), prefix);
      const [mode] = await retrieveBindings(read);
      expect(mode.virtual).toBe(false);
      expect(mode.index).toBe(0);
    });

    it("should keep the index channels of two time fields", async () => {
      const prefix = uniqueName("src");
      const first = await createIndex(`${prefix}_t1`);
      const second = await createIndex(`${prefix}_t2`);
      const temp = await createStoredOn(first, prefix)("temp");
      const bound = createBound(
        { t1: first.key, t2: second.key, temp: temp.key },
        "t1",
        undefined,
        ["t2"],
      );
      const { read, plan } = await deploy(bound, prefix);
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        first.key,
        second.key,
        temp.key,
      ]);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, 0, 0]);
    });

    it("should keep the index channel of a field when the message has no time field", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_t1`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound(
        { t1: index.key, temp: temp.key },
        undefined,
        undefined,
        ["t1"],
      );
      const { read, plan } = await deploy(bound, prefix, {
        channels: { "/temp": temp.key },
      });
      expect(read.time).toBeUndefined();
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        index.key,
        temp.key,
      ]);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, 0]);
      expect(plan.channels.creates).toEqual([]);
    });

    it("should keep the index channel of a field beside a time field on a data channel", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_t1`);
      const stamp = await createTimestamp(`${prefix}_ts`, index);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound(
        { ts: stamp.key, t1: index.key, temp: temp.key },
        "ts",
        undefined,
        ["t1"],
      );
      const { read, plan } = await deploy(bound, prefix, {
        channels: { "/ts": stamp.key, "/temp": temp.key },
      });
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        stamp.key,
        index.key,
        temp.key,
      ]);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, 0, 0]);
      expect(plan.channels.creates).toEqual([]);
    });

    it("should replace the index channel of a field that takes a constant default", async () => {
      const prefix = uniqueName("src");
      const first = await createIndex(`${prefix}_t1`);
      const second = await createIndex(`${prefix}_t2`);
      const temp = await createStoredOn(first, prefix)("temp");
      const bound = createBound(
        { t1: first.key, t2: second.key, temp: temp.key },
        "t1",
        undefined,
        ["t2"],
      );
      bound.fields[1] = ICD.parseDefault(bound.fields[1], "2026-01-02T03:04:05Z");
      bound.message.payload.fields = bound.fields;
      const plan = await planMessage(rebind(bound), prefix);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, second.key, 0]);
    });

    it("should give a data channel to a former time field read again after the time moved", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_sent_at`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound(
        { temp: temp.key, sent_at: 0, logged_at: index.key },
        "logged_at",
        undefined,
        ["sent_at"],
      );
      const sentAt = bound.fields[1];
      const { read } = await deploy(rebind(bound), prefix, {
        channels: { "/temp": temp.key, "/sent_at": index.key },
      });
      expect(read.time).toBe(bound.fields[2].key);
      const channels = await retrieveBindings(read);
      const sent =
        channels[read.bindings.findIndex(({ field }) => field === sentAt.key)];
      expect(sent.key).not.toBe(index.key);
      expect(sent.isIndex).toBe(false);
      expect(sent.index).toBe(0);
    });

    it("should give no field an index channel stored for it", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_sent_at`);
      const bound = createBound(
        { temp: 0, sent_at: 0, logged_at: 0 },
        "logged_at",
        undefined,
        ["sent_at"],
      );
      const { read } = await deploy(rebind(bound), prefix, {
        channels: { "/sent_at": index.key },
      });
      const channels = await retrieveBindings(read);
      expect(channels.map(({ isIndex, index }) => [isIndex, index])).toEqual([
        [false, 0],
        [false, 0],
      ]);
    });

    it("should give a data channel to a former time field when the message takes poll time", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_sent_at`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound({ temp: temp.key, sent_at: 0 }, undefined, undefined, [
        "sent_at",
      ]);
      const sentAt = bound.fields[1];
      const { read } = await deploy(rebind(bound), prefix, {
        channels: { "/temp": temp.key, "/sent_at": index.key },
      });
      expect(read.time).toBeUndefined();
      const channels = await retrieveBindings(read);
      expect(channels.filter(({ isIndex }) => isIndex)).toEqual([]);
      const sent =
        channels[read.bindings.findIndex(({ field }) => field === sentAt.key)];
      expect(sent.key).not.toBe(index.key);
      expect(sent.index).toBe(0);
    });

    it("should drop the index channel of the old time field when the time field changes", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const temp = await createStoredOn(index, prefix)("temp");
      const bound = createBound(
        { t1: index.key, t2: 0, temp: temp.key },
        "t1",
        undefined,
        ["t2"],
      );
      const [t1, t2] = bound.fields;
      const read = bound.source.messages[0];
      read.bindings = read.bindings.filter(({ field }) => field !== t2.key);
      bound.source.messages[0] = ICD.withTime(read, t2.key, true);
      const { read: deployed, plan } = await deploy(rebind(bound), prefix, {
        channels: { "/temp": temp.key },
      });
      expect(deployed.time).toBe(t2.key);
      expect(deployed.bindings.map(({ field }) => field)).not.toContain(t1.key);
      const channels = await retrieveBindings(deployed);
      expect(channels.map(({ key }) => key)).toEqual([temp.key]);
      expect(plan.channels.creates).toEqual([]);
    });
  });

  describe("a source with a message for each kind", () => {
    it("should give two time fields of the same name no channel", async () => {
      const prefix = uniqueName("src");
      const bound = createKinds([
        { index: "ts", fields: ["rpm"] },
        { index: "ts", fields: ["code"] },
      ]);
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_rpm`],
        [`${prefix}_code`],
      ]);
    });

    it("should give a time field no channel when another message has one for its own", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_ts`);
      const [rpm] = await createOldChannels(client, [
        {
          name: `${prefix}_rpm`,
          dataType: "float64",
          index: index.key,
        },
      ]);
      const bound = createKinds([
        { index: "ts", fields: ["rpm"], channels: { ts: index.key, rpm: rpm.key } },
        { index: "ts", fields: ["code"] },
      ]);
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_ts`, `${prefix}_rpm`],
        [`${prefix}_code`],
      ]);
    });

    it("should name both new value channels of the same name after their kinds", async () => {
      const prefix = uniqueName("src");
      const bound = createKinds([
        { index: "ts", fields: ["rpm", "status"] },
        { index: "time", fields: ["code", "status"] },
      ]);
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_rpm`, `${prefix}_rpm_status`],
        [`${prefix}_code`, `${prefix}_code_status`],
      ]);
    });

    it("should name new channels of the same name after their text and binary messages", async () => {
      const prefix = uniqueName("src");
      const messages: icd.Message[] = [
        {
          key: uuid.create(),
          name: "Line",
          payload: icd.textPayloadZ.parse({
            format: "text",
            fields: [
              icd.textFieldZ.parse({
                key: uuid.create(),
                name: "level",
                encoding: "delimited",
                position: 1,
              }),
            ],
          }),
          replies: [],
        },
        {
          key: uuid.create(),
          name: "plant/frame",
          payload: icd.binaryPayloadZ.parse({
            format: "binary",
            fields: [
              icd.binaryFieldZ.parse({
                key: uuid.create(),
                name: "level",
                kind: "float",
                bitLength: 32,
              }),
            ],
          }),
          replies: [],
        },
      ];
      const source = createSource(messages[0]);
      source.messages.push(createSource(messages[1]).messages[0]);
      const bound = messages.map((message, read) => ({
        source,
        read,
        message,
        fields: message.payload.fields,
      }));
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_Line_level`],
        [`${prefix}_plant_frame_level`],
      ]);
    });
  });
});

describe("a task from v0.62.1", () => {
  /** Channels as v0.62.1 made them: an index channel, and data channels on it. */
  const createReleased = async (prefix: string, time: string, names: string[]) => {
    const index = await createIndex(`${prefix}_${time}`);
    const data = await Promise.all(names.map(createStoredOn(index, prefix)));
    return { index: index.key, data: data.map(({ key }) => key) };
  };

  const keysOf = ({ source, read }: ICD.BoundMessage<ICD.ReadSource>): channel.Key[] =>
    source.messages[read].bindings.map(({ channel }) => channel);

  describe.each([
    { timing: "a field", time: "ts" },
    { timing: "arrival", time: undefined },
  ])("timed by $timing", ({ time }) => {
    const createTask = async (added: string[]) => {
      const prefix = uniqueName("src");
      const names = ["rpm", "temp"];
      const { index, data } = await createReleased(prefix, time ?? "time", names);
      const channels = {
        rpm: data[0],
        temp: data[1],
        ...(time == null ? {} : { [time]: index }),
      };
      const bound = createKinds([
        { index: time, fields: [...names, ...added], channels },
      ]);
      const kept = time == null ? data : [index, ...data];
      return { prefix, bound, kept };
    };

    it("should keep every channel when nothing changed", async () => {
      const { prefix, bound, kept } = await createTask([]);
      await deployKinds(prefix, bound);
      expect(keysOf(bound[0])).toEqual(kept);
    });

    it("should keep every channel when it gets one new field", async () => {
      const { prefix, bound, kept } = await createTask(["flow"]);
      await deployKinds(prefix, bound);
      const keys = keysOf(bound[0]);
      expect(keys.slice(0, -1)).toEqual(kept);
      const flow = await client.channels.retrieve(keys[kept.length]);
      expect(flow.name).toBe(`${prefix}_flow`);
    });
  });

  it("should keep every channel of two messages with an index each when both get a new field", async () => {
    const prefix = uniqueName("src");
    const a = await createReleased(prefix, "a_ts", ["rpm"]);
    const b = await createReleased(prefix, "b_ts", ["code"]);
    const bound = createKinds([
      {
        index: "a_ts",
        fields: ["rpm", "flow"],
        channels: { a_ts: a.index, rpm: a.data[0] },
      },
      {
        index: "b_ts",
        fields: ["code", "level"],
        channels: { b_ts: b.index, code: b.data[0] },
      },
    ]);
    await deployKinds(prefix, bound);
    expect(keysOf(bound[0]).slice(0, 2)).toEqual([a.index, ...a.data]);
    expect(keysOf(bound[1]).slice(0, 2)).toEqual([b.index, ...b.data]);
  });
});

describe("writtenChannels", () => {
  const source = (disabled: boolean, ...channels: channel.Key[]) => ({
    icd: uuid.create(),
    disabled,
    messages: [
      {
        message: uuid.create(),
        bindings: channels.map((ch) => ({ field: uuid.create(), channel: ch })),
      },
    ],
  });

  it("should count the channels of a disabled source", () => {
    expect(ICD.writtenChannels([source(false, 1), source(true, 2)])).toEqual(
      new Set([1, 2]),
    );
  });

  it("should add also and leave out unbound fields", () => {
    expect(ICD.writtenChannels([source(false, 0, 3)], [4, 0])).toEqual(new Set([3, 4]));
  });
});
