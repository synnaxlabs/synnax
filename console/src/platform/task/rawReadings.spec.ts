// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, opcua, type task } from "@synnaxlabs/client";
import { createTestClient, requestsTo, spyOnSend } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Task } from "@/platform/task";

const client = createTestClient();

const createChannel = async (ch: Partial<channel.New> = {}): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueName("tank"),
    dataType: "float32",
    ...ch,
  });

const retrieve = async (key?: channel.Key): Promise<channel.Channel> => {
  if (key == null) throw new Error("the input has no raw channel");
  return await client.channels.retrieve(key);
};

/** Deploys inputs that had no channels before, in the order of their bindings. */
const deployNew = async (
  bindings: Task.ReadBinding[],
  taskKey: task.Key = uuid.create(),
): Promise<void> =>
  await Task.bindRawChannels(
    client,
    taskKey,
    [],
    bindings.map((binding, i) => ({ key: `${i}`, binding })),
  );

/** Creates a read task that writes the values and the raw readings of one input. */
const createTask = async (
  ch: channel.Key,
  raw: channel.Key,
  key: task.Key = uuid.create(),
): Promise<task.Key> => {
  await client.tasks.create({
    key,
    name: uniqueName("task"),
    type: "opc_read",
    config: opcua.readConfigZ.parse({
      channels: [
        { key: "a", nodeName: "a", nodeId: "a", channel: ch, raw: { channel: raw } },
      ],
    }),
  });
  return key;
};

describe("rawReadings", () => {
  describe("rawChannelName", () => {
    it("should name the raw readings of scaled values without the suffix", () => {
      expect(Task.rawChannelName("tank")).toBe("tank_raw");
      expect(Task.rawChannelName("tank_scaled")).toBe("tank_raw");
      expect(Task.rawChannelName("tank_scaled_2")).toBe("tank_scaled_2_raw");
    });
  });

  describe("unbindRead", () => {
    it("should ask for new channels, and keep whether the input saves readings", () => {
      expect(Task.unbindRead({ channel: 7, raw: { channel: 8 } })).toEqual({
        channel: 0,
        raw: { channel: 0 },
      });
      expect(Task.unbindRead({ channel: 7 })).toEqual({ channel: 0 });
    });
  });

  describe("readInputs", () => {
    it("should leave out the disabled channels", () => {
      const on = { key: "a", channel: 1, disabled: false };
      const off = { key: "b", channel: 2, disabled: true };
      expect(Task.readInputs([on, off])).toEqual([{ key: "a", binding: on }]);
    });
  });

  describe("bindRawChannels", () => {
    it("should create a raw channel beside the channel of the values", async () => {
      const project = await client.projects.create({ name: uniqueName("project") });
      const ch = await createChannel({ project: project.key });
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      const raw = await retrieve(binding.raw?.channel);
      expect(raw.name).toBe(`${ch.name}_raw`);
      expect(raw.dataType.toString()).toBe("float32");
      expect(raw.virtual).toBe(false);
      expect(raw.project).toBe(project.key);
    });

    it("should save the readings of a virtual channel to a virtual channel", async () => {
      const ch = await createChannel({ virtual: true });
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      expect((await retrieve(binding.raw?.channel)).virtual).toBe(true);
    });

    it("should save the readings of an integer channel with their fraction", async () => {
      const ch = await createChannel({ dataType: "int16" });
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      const raw = await retrieve(binding.raw?.channel);
      expect(raw.dataType.toString()).toBe("float64");
    });

    it("should create no channel for an input that holds no numbers", async () => {
      const ch = await createChannel({ dataType: "string", virtual: true });
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      expect(binding.raw).toEqual({ channel: 0 });
      expect(await client.channels.retrieve([`${ch.name}_raw`])).toHaveLength(0);
    });

    it("should send nothing when no input asks for a raw channel", async () => {
      const own = createTestClient();
      const ch = await createChannel();
      const send = spyOnSend(own);
      const inputs = [
        { key: "a", binding: { channel: ch.key } },
        { key: "b", binding: { channel: ch.key, raw: { channel: 5 } } },
      ];
      await Task.bindRawChannels(own, uuid.create(), inputs, inputs);
      expect(requestsTo(send, "/channel/retrieve")).toHaveLength(0);
      expect(requestsTo(send, "/channel/create")).toHaveLength(0);
      expect(inputs[1].binding.raw).toEqual({ channel: 5 });
    });

    it("should create the raw channels of all inputs in one request", async () => {
      const own = createTestClient();
      const bindings: Task.ReadBinding[] = [];
      for (let i = 0; i < 3; i++)
        bindings.push({ channel: (await createChannel()).key, raw: { channel: 0 } });
      const send = spyOnSend(own);
      await Task.bindRawChannels(
        own,
        uuid.create(),
        [],
        bindings.map((binding, i) => ({ key: `${i}`, binding })),
      );
      expect(requestsTo(send, "/channel/create")).toHaveLength(1);
      expect(new Set(bindings.map(({ raw }) => raw?.channel)).size).toBe(3);
    });

    it("should give an input whose channel changed another raw channel", async () => {
      const [first, second] = [await createChannel(), await createChannel()];
      const raw = await createChannel({ name: `${first.name}_raw` });
      const binding: Task.ReadBinding = {
        channel: second.key,
        raw: { channel: raw.key },
      };
      await Task.bindRawChannels(
        client,
        uuid.create(),
        [{ key: "a", binding: { channel: first.key, raw: { channel: raw.key } } }],
        [{ key: "a", binding }],
      );
      expect((await retrieve(binding.raw?.channel)).name).toBe(`${second.name}_raw`);
    });

    it("should take back the channel that an input saved its readings to", async () => {
      const ch = await createChannel();
      const first: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      const key = uuid.create();
      await deployNew([first], key);
      const raw = await retrieve(first.raw?.channel);
      await createTask(ch.key, raw.key, key);
      const again: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([again], key);
      expect(again.raw).toEqual({ channel: raw.key });
    });

    it("should not take a channel that another task writes", async () => {
      const ch = await createChannel();
      const raw = await createChannel({ name: `${ch.name}_raw` });
      await createTask(ch.key, raw.key);
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      expect((await retrieve(binding.raw?.channel)).name).toBe(`${ch.name}_raw_2`);
    });

    it("should not take a channel of another data type", async () => {
      const ch = await createChannel();
      await createChannel({ name: `${ch.name}_raw`, dataType: "int32" });
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await deployNew([binding]);
      const raw = await retrieve(binding.raw?.channel);
      expect(raw.name).toBe(`${ch.name}_raw_2`);
      expect(raw.dataType.toString()).toBe("float32");
    });

    it("should not take a raw channel that another input of the task keeps", async () => {
      const ch = await createChannel();
      const raw = await createChannel({ name: `${ch.name}_raw` });
      const kept = {
        key: "a",
        binding: { channel: ch.key, raw: { channel: raw.key } },
      };
      const binding: Task.ReadBinding = { channel: ch.key, raw: { channel: 0 } };
      await Task.bindRawChannels(
        client,
        uuid.create(),
        [kept],
        [kept, { key: "b", binding }],
      );
      expect((await retrieve(binding.raw?.channel)).name).toBe(`${ch.name}_raw_2`);
    });
  });
});
