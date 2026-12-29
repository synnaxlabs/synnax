// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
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

const createTimestamp = async (name: string) =>
  await client.channels.create({ name, dataType: "timestamp" });

/** @returns a function that creates a float channel. */
const createStored = (prefix: string) => async (name: string) =>
  await client.channels.create({ name: `${prefix}_${name}`, dataType: "float64" });

const retrieveBindings = async ({ bindings }: { bindings: icd.ReadBinding[] }) =>
  await Promise.all(
    bindings.map(async ({ channel }) => await client.channels.retrieve(channel)),
  );

interface Kind {
  /** The name of its time field, if any. */
  time?: string;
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
  return kinds.map(({ time, fields: names, channels = {} }, read) => {
    const timeField =
      time == null
        ? undefined
        : icd.jsonFieldZ.parse({
            key: uuid.create(),
            name: time,
            pointer: `/${time}`,
            type: "timestamp",
            timeFormat: "unix_ms",
          });
    const fields = [
      ...(timeField == null ? [] : [timeField]),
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
      time: timeField?.key,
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
      const old = await client.channels.create({
        name: `${prefix}_old`,
        dataType: "float64",
      });
      const message = createMessage();
      const [level] = message.payload.fields;
      const props = { channels: { [level.key]: old.key } };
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
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "float64",
    });
    await client.channels.delete(old.key);
    const bound = createBound({ temp: old.key });
    const plan = await planMessage(bound, prefix);
    expect(plan.fields[0].replaces).toBe(0);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).name).toBe(`${prefix}_temp`);
  });

  it("should give each field of a new message a stored channel", async () => {
    const prefix = uniqueName("src");
    const bound = createBound({ temp: 0, ts: 0 }, "ts");
    const plan = await planMessage(bound, prefix);
    await ICD.applyMessage(client, bound, plan);
    const channels = await retrieveBindings(bound.source.messages[0]);
    expect(
      channels.map(({ name, virtual }) => ({
        name,
        virtual,
      })),
    ).toEqual([
      { name: `${prefix}_temp`, virtual: false },
      { name: `${prefix}_ts`, virtual: false },
    ]);
  });

  it("should plan a float64 channel for a scaled integer field", async () => {
    const bound = createBound({ count: 0 }, undefined, { type: "integer", scale: 0.5 });
    const plan = await planMessage(bound, uniqueName("src"));
    expect(plan.fields[0].dataType).toBe("float64");
  });

  it("should replace the integer channel of a field that gains a scale", async () => {
    const prefix = uniqueName("src");
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "int64",
    });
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
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "int64",
    });
    const bound = createBound({ count: 0 }, undefined, { type: "integer", offset: 4 });
    const props = { channels: { "/count": old.key } };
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
    const props = { channels: { "/count": old.key } };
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

  it("should plan a float64 channel for an integer field read through a scale", async () => {
    const bound = createBound({ count: 0 }, undefined, { type: "integer" });
    bound.source.messages[0].bindings[0].scale = uuid.create();
    const plan = await planMessage(bound, uniqueName("src"));
    expect(plan.fields[0].dataType).toBe("float64");
  });

  it("should keep the integer channel of a field that a read puts through a scale", async () => {
    const prefix = uniqueName("src");
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "int64",
      virtual: true,
    });
    const bound = createBound({ count: old.key }, undefined, { type: "integer" });
    const scale = uuid.create();
    bound.source.messages[0].bindings[0].scale = scale;
    const plan = await planMessage(bound, prefix);
    expect(plan.fields[0].channel).toBe(old.key);
    expect(plan.fields[0].binding.scale).toBe(scale);
  });

  it("should drop the scale of a field that no longer holds numbers", async () => {
    const bound = createBound({ note: 0 }, undefined, { type: "string" });
    bound.source.messages[0].bindings[0].scale = uuid.create();
    const plan = await planMessage(bound, uniqueName("src"));
    expect(plan.fields[0].binding.scale).toBeUndefined();
    expect(plan.fields[0].dataType).toBe("string");
  });

  it("should drop the raw readings of a field that no longer holds numbers", async () => {
    const raw = { channel: 5 };
    const text = createBound({ note: 0 }, undefined, { type: "string" });
    text.source.messages[0].bindings[0].raw = raw;
    const number = createBound({ count: 0 }, undefined, { type: "integer" });
    number.source.messages[0].bindings[0].raw = raw;
    const [dropped, kept] = [
      await planMessage(text, uniqueName("src")),
      await planMessage(number, uniqueName("src")),
    ];
    expect(dropped.fields[0].binding.raw).toBeUndefined();
    expect(kept.fields[0].binding.raw).toEqual(raw);
  });

  it("should plan a new channel when the stored channel was deleted", async () => {
    const prefix = uniqueName("src");
    const old = await client.channels.create({
      name: `${prefix}_old`,
      dataType: "float64",
    });
    await client.channels.delete(old.key);
    const bound = createBound({ temp: 0 });
    const props = { channels: { "/temp": old.key } };
    const plan = await planMessage(bound, prefix, props);
    await ICD.applyMessage(client, bound, plan);
    const key = bound.source.messages[0].bindings[0].channel;
    expect(key).not.toBe(0);
    expect(key).not.toBe(old.key);
    expect((await client.channels.retrieve(key)).name).toBe(`${prefix}_temp`);
  });

  it("should leave only the stored channel that another message writes", async () => {
    const prefix = uniqueName("src");
    const [shared, stored] = await Promise.all(
      ["temp", "pressure"].map(createStored(prefix)),
    );
    const bound = createBound({ temp: 0, pressure: 0 });
    const props = {
      channels: { "/temp": shared.key, "/pressure": stored.key },
    };
    const plan = await planMessage(bound, prefix, props, new Set([shared.key]));
    await ICD.applyMessage(client, bound, plan);
    const [temp, pressure] = await retrieveBindings(bound.source.messages[0]);
    expect(temp.name).toBe(`${prefix}_temp_2`);
    expect(pressure.key).toBe(stored.key);
  });

  it("should take back a stored channel beside another written one", async () => {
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

  describe("a time field", () => {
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
      const stamp = await createTimestamp(`${prefix}_ts`);
      const temp = await createStored(prefix)("temp");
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
      const stamp = await createTimestamp(`${prefix}_t2`);
      const temp = await createStored(prefix)("temp");
      const bound = createBound(
        { t1: 0, t2: stamp.key, temp: temp.key },
        "t1",
        undefined,
        ["t2"],
      );
      const [t1, t2] = bound.fields;
      bound.source.messages[0] = ICD.withTime(bound.source.messages[0], t2.key);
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
      const temp = await createStored(prefix)("temp");
      const bound = createBound({ ts: 0, temp: temp.key }, undefined, undefined, [
        "ts",
      ]);
      const [ts, tempField] = bound.fields;
      bound.source.messages[0] = ICD.withTime(bound.source.messages[0], ts.key);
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
      const read = ICD.withTime({ message, bindings: [] }, ts.key);
      read.bindings.push({ field: temp.key, channel: 0 });
      bound.source.messages[0] = read;
      const { read: deployed, plan } = await deploy(rebind(bound), prefix);
      expect(deployed.time).toBe(ts.key);
      expect(deployed.bindings.map(({ field }) => field)).toEqual([temp.key]);
      expect(plan.channels.creates.map(({ name }) => name)).toEqual([`${prefix}_temp`]);
    });

    it("should give no channel to a time field with no binding", async () => {
      const prefix = uniqueName("src");
      const temp = await createStored(prefix)("temp");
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
    });

    it("should keep the channel of a timestamp field when the message has no time field", async () => {
      const prefix = uniqueName("src");
      const t1 = await createTimestamp(`${prefix}_t1`);
      const temp = await createStored(prefix)("temp");
      const bound = createBound({ t1: t1.key, temp: temp.key }, undefined, undefined, [
        "t1",
      ]);
      const { read, plan } = await deploy(bound, prefix, {
        channels: { "/temp": temp.key },
      });
      expect(read.time).toBeUndefined();
      expect(read.bindings.map(({ channel }) => channel)).toEqual([t1.key, temp.key]);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, 0]);
      expect(plan.channels.creates).toEqual([]);
    });

    it("should keep the channel of a timestamp field beside a time field with one", async () => {
      const prefix = uniqueName("src");
      const t1 = await createTimestamp(`${prefix}_t1`);
      const stamp = await createTimestamp(`${prefix}_ts`);
      const temp = await createStored(prefix)("temp");
      const bound = createBound(
        { ts: stamp.key, t1: t1.key, temp: temp.key },
        "ts",
        undefined,
        ["t1"],
      );
      const { read, plan } = await deploy(bound, prefix, {
        channels: { "/ts": stamp.key, "/temp": temp.key },
      });
      expect(read.bindings.map(({ channel }) => channel)).toEqual([
        stamp.key,
        t1.key,
        temp.key,
      ]);
      expect(plan.fields.map(({ replaces }) => replaces)).toEqual([0, 0, 0]);
      expect(plan.channels.creates).toEqual([]);
    });
  });

  describe("a source with a message for each kind", () => {
    it("should give two time fields of the same name no channel", async () => {
      const prefix = uniqueName("src");
      const bound = createKinds([
        { time: "ts", fields: ["rpm"] },
        { time: "ts", fields: ["code"] },
      ]);
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_rpm`],
        [`${prefix}_code`],
      ]);
    });

    it("should give a time field no channel when another message has one for its own", async () => {
      const prefix = uniqueName("src");
      const ts = await createTimestamp(`${prefix}_ts`);
      const rpm = await client.channels.create({
        name: `${prefix}_rpm`,
        dataType: "float64",
      });
      const bound = createKinds([
        { time: "ts", fields: ["rpm"], channels: { ts: ts.key, rpm: rpm.key } },
        { time: "ts", fields: ["code"] },
      ]);
      expect(await deployKinds(prefix, bound)).toEqual([
        [`${prefix}_ts`, `${prefix}_rpm`],
        [`${prefix}_code`],
      ]);
    });

    it("should name both new value channels of the same name after their kinds", async () => {
      const prefix = uniqueName("src");
      const bound = createKinds([
        { time: "ts", fields: ["rpm", "status"] },
        { time: "time", fields: ["code", "status"] },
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

// The upgrade from v0.62 leaves a time field no channel.
describe("a task from v0.62.1", () => {
  const keysOf = ({ source, read }: ICD.BoundMessage<ICD.ReadSource>): channel.Key[] =>
    source.messages[read].bindings.map(({ channel }) => channel);

  const createData = async (prefix: string, names: string[]) =>
    await Promise.all(names.map(async (n) => (await createStored(prefix)(n)).key));

  describe.each([
    { timing: "a field", time: "ts" },
    { timing: "arrival", time: undefined },
  ])("timed by $timing", ({ time }) => {
    const createTask = async (added: string[]) => {
      const prefix = uniqueName("src");
      const names = ["rpm", "temp"];
      const kept = await createData(prefix, names);
      const channels = { rpm: kept[0], temp: kept[1] };
      const bound = createKinds([{ time, fields: [...names, ...added], channels }]);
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

  it("should keep every channel of two messages when both get a new field", async () => {
    const prefix = uniqueName("src");
    const [rpm, code] = await createData(prefix, ["rpm", "code"]);
    const bound = createKinds([
      { time: "a_ts", fields: ["rpm", "flow"], channels: { rpm } },
      { time: "b_ts", fields: ["code", "level"], channels: { code } },
    ]);
    await deployKinds(prefix, bound);
    expect(bound.map((b) => keysOf(b)[0])).toEqual([rpm, code]);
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
