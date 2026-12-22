// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bus, type channel, icd, udp } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { array, uuid } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { ICD } from "@/platform/icd";
import {
  createEntry,
  createModeEntry,
  createModeField,
  MODE,
  setField,
} from "@/platform/icd/testutil";
import type { Task } from "@/platform/task";

const client = createTestClient();

// The Core reads the enabled entries of a task as one stream, so they share a format.
const text = (...names: string[]): icd.TextPayload =>
  icd.textPayloadZ.parse({
    format: "text",
    fields: names.map((name) =>
      icd.delimitedTextFieldZ.parse({ name, encoding: "delimited" }),
    ),
  });

const channelOf = ({ messages }: bus.ReadEntry) => messages[0].bindings[0].channel;

describe("ICD.configureEntries", () => {
  it("should create and bind a channel named after the device and the entry for each field", async () => {
    const name = uniqueName("port");
    const entries = [
      await createEntry(client, text("temperature")),
      await createEntry(client, text("pressure")),
    ];
    await ICD.configureEntries(client, entries, { name }, {});
    const channels = await client.channels.retrieve(entries.map(channelOf));
    expect(channels.map((ch) => ch.name)).toEqual([
      `${name}_1_temperature`,
      `${name}_2_pressure`,
    ]);
  });

  it("should tell apart the channels of two entries that read one ICD", async () => {
    const name = uniqueName("port");
    const first = await createEntry(client, text("pressure"));
    const entries = [first, bus.readEntryZ.parse({ ...first, key: undefined })];
    await ICD.configureEntries(client, entries, { name }, {});
    const channels = await client.channels.retrieve(entries.map(channelOf));
    expect(channels.map((ch) => ch.name)).toEqual([
      `${name}_1_pressure`,
      `${name}_2_pressure`,
    ]);
  });

  it("should keep the channel of a field when it configures again", async () => {
    const dev = { name: uniqueName("port") };
    const entries = [await createEntry(client, text("temperature"))];
    const stored = {};
    await ICD.configureEntries(client, entries, dev, stored);
    const first = channelOf(entries[0]);
    await ICD.configureEntries(client, entries, dev, stored);
    expect(channelOf(entries[0])).toBe(first);
  });

  it("should reuse the channels of a deploy that failed after its first message", async () => {
    const dev = { name: uniqueName("port") };
    const entries = [
      await createEntry(client, text("temperature")),
      await createEntry(client, text("pressure")),
    ];
    const stored: Task.StoredChannels["read"] = {};
    const original = client.channels.create.bind(client.channels);
    const create = vi
      .spyOn(client.channels, "create")
      .mockImplementation(async (channels, options) => {
        if (
          array.toArray(channels).some(({ name }) => name.startsWith(`${dev.name}_2_`))
        )
          throw new Error("connection lost");
        return await original(channels, options);
      });
    // A failed deploy drops its copy of the config, so the retry starts from entries.
    const failed = structuredClone(entries);
    await expect(ICD.configureEntries(client, failed, dev, stored)).rejects.toThrow(
      "connection lost",
    );
    create.mockRestore();
    await ICD.configureEntries(client, entries, dev, stored);
    expect(channelOf(entries[0])).toBe(channelOf(failed[0]));
    const channels = await client.channels.retrieve(entries.map(channelOf));
    expect(channels.map((ch) => ch.name)).toEqual([
      `${dev.name}_1_temperature`,
      `${dev.name}_2_pressure`,
    ]);
  });

  it("should skip a disabled entry", async () => {
    const entries = [
      await createEntry(client, text("temperature")),
      await createEntry(client, text("pressure"), { disabled: true }),
    ];
    await ICD.configureEntries(client, entries, { name: uniqueName("port") }, {});
    expect(channelOf(entries[0])).not.toBe(0);
    expect(channelOf(entries[1])).toBe(0);
  });

  it("should not give an entry the stored channel that a disabled entry binds", async () => {
    const dev = { name: uniqueName("port") };
    const first = await createEntry(client, text("pressure"));
    const stored: Task.StoredChannels["read"] = {};
    await ICD.configureEntries(client, [first], dev, stored);
    const bound = channelOf(first);
    const disabled = { ...first, disabled: true };
    const entry = bus.readEntryZ.parse({
      ...first,
      key: undefined,
      messages: first.messages.map((read) => ({
        ...read,
        bindings: read.bindings.map((b) => ({ ...b, channel: 0 })),
      })),
    });
    const { message } = first.messages[0];
    stored[ICD.Stored.key(entry.key, message)] =
      stored[ICD.Stored.key(first.key, message)];
    await ICD.configureEntries(client, [disabled, entry], dev, stored);
    expect(channelOf(disabled)).toBe(bound);
    expect(channelOf(entry)).not.toBe(0);
    expect(channelOf(entry)).not.toBe(bound);
  });

  it("should refuse an entry that reads no fields, named by its position", async () => {
    const entries = [
      await createEntry(client, text("temperature"), { disabled: true }),
      await createEntry(client, text()),
    ];
    await expect(
      ICD.configureEntries(client, entries, { name: uniqueName("port") }, {}),
    ).rejects.toThrow("The task reads no fields of entry 2");
  });

  describe("multiplexed fields", () => {
    /**
     * Configures entry, and then creates a task that reads it, so it fails when the
     * Core refuses the channels.
     *
     * @returns the channel of each field, by name, with the name of its index.
     */
    const deploy = async (
      entry: bus.ReadEntry,
      dev: { name: string },
      stored: Task.StoredChannels["read"] = {},
    ): Promise<Record<string, { key: channel.Key; name: string; index: string }>> => {
      await ICD.configureEntries(client, [entry], dev, stored);
      const { key: rack } = await client.racks.create({
        name: uniqueName("udp_rack"),
        integrations: ["udp"],
      });
      const { key: device } = await client.udp.sockets.create({
        rack,
        name: uniqueName("udp_socket"),
        local: { port: 5032 },
      });
      await client.tasks.create({
        name: "read",
        type: "udp_read",
        rack,
        config: udp.readConfigZ.parse({ device, entries: [entry] }),
      });
      const { messages } = await client.icds.retrieve(entry.icd);
      const { bindings } = entry.messages[0];
      const deployed = await Promise.all(
        bindings.map(async (binding) => {
          const ch = await client.channels.retrieve(binding.channel);
          const { name: index } = await client.channels.retrieve(ch.index);
          const fields: ICD.Field[] = messages[0].payload.fields;
          const field = fields.find(({ key }) => key === binding.field);
          assertDefined(field);
          return [field.name, { key: ch.key, name: ch.name, index }] as const;
        }),
      );
      return Object.fromEntries(deployed);
    };

    it("should give the fields that each multiplexor value selects an index named after it", async () => {
      const dev = { name: uniqueName("port") };
      const { speed, torque, power } = await deploy(
        await createModeEntry(
          client,
          createModeField("speed", 1, [1]),
          createModeField("torque", 1, [10, 2]),
          createModeField("power", 1, [7, 3, 5, 4]),
        ),
        dev,
      );
      expect(speed).toMatchObject({
        name: `${dev.name}_1_speed`,
        index: `${dev.name}_1_mode_1_time`,
      });
      expect(torque).toMatchObject({
        name: `${dev.name}_1_torque`,
        index: `${dev.name}_1_mode_2_10_time`,
      });
      expect(power).toMatchObject({
        name: `${dev.name}_1_power`,
        index: `${dev.name}_1_mode_3_to_5_7_time`,
      });
    });

    it("should keep the plain index name for the fields that each payload holds", async () => {
      const dev = { name: uniqueName("port") };
      const deployed = await deploy(
        await createModeEntry(
          client,
          MODE,
          createModeField("speed", 1, [1]),
          createModeField("torque", 1, [2]),
          createModeField("level", 2, [1], { default: "0" }),
        ),
        dev,
      );
      // The bindings keep the order of the message.
      expect(
        Object.entries(deployed).map(([field, { index }]) => [field, index]),
      ).toEqual([
        ["mode", `${dev.name}_1_time`],
        ["speed", `${dev.name}_1_mode_1_time`],
        ["torque", `${dev.name}_1_mode_2_time`],
        ["level", `${dev.name}_1_time`],
      ]);
    });

    it.each([
      ["no multiplexor selects", "time", [], []],
      ["the same multiplexor values select", "mode_1_to_2_time", [1, 2], [2, 1]],
    ])("should give fields that %s one index, %s", async (_, index, first, second) => {
      const dev = { name: uniqueName("port") };
      const { speed, torque } = await deploy(
        await createModeEntry(
          client,
          createModeField("speed", 1, first),
          createModeField("torque", 2, second),
        ),
        dev,
      );
      expect([speed.index, torque.index]).toEqual([
        `${dev.name}_1_${index}`,
        `${dev.name}_1_${index}`,
      ]);
    });

    it("should keep every channel when it configures again, from the bindings or the stored channels", async () => {
      const dev = { name: uniqueName("port") };
      const entry = await createModeEntry(
        client,
        MODE,
        createModeField("speed", 1, [1]),
        createModeField("torque", 1, [2]),
      );
      const stored: Task.StoredChannels["read"] = {};
      const first = await deploy(entry, dev, stored);
      const kept = structuredClone(stored);
      expect(Object.values(Object.values(stored)[0].channels).toSorted()).toEqual(
        Object.values(first)
          .map(({ key }) => key)
          .toSorted(),
      );
      expect(await deploy(entry, dev, stored)).toEqual(first);
      entry.messages[0].bindings.forEach((b) => (b.channel = 0));
      expect(await deploy(entry, dev, stored)).toEqual(first);
      expect(stored).toEqual(kept);
    });

    // MODE selects the fields at these values, or each payload holds a field with none.
    // The message holds the field that moves before the others.
    it.each([
      {
        move: "from no value to a value",
        from: [],
        to: [2],
        others: { speed: [] },
        index: "mode_2_time",
      },
      {
        move: "from the only value to no value",
        from: [1],
        to: [],
        others: { speed: [1], torque: [1] },
        index: "time",
      },
      {
        move: "from the only value to another",
        from: [1],
        to: [2],
        others: { speed: [1] },
        index: "mode_2_time",
      },
      {
        move: "to the value of another field",
        from: [1],
        to: [2],
        others: { speed: [1], torque: [2] },
        index: "mode_2_time",
      },
      {
        move: "to a value that no field has",
        from: [1],
        to: [3],
        others: { speed: [1], torque: [2] },
        index: "mode_3_time",
      },
    ])(
      "should replace only the channel of a field that moves $move",
      async ({ from, to, others, index }) => {
        const dev = { name: uniqueName("port") };
        const moved = createModeField("gear", 3, from);
        const entry = await createModeEntry(
          client,
          moved,
          ...Object.entries(others).map(([name, values], i) =>
            createModeField(name, i + 1, values),
          ),
        );
        const stored = {};
        const { gear: old, ...kept } = await deploy(entry, dev, stored);
        const { message } = entry.messages[0];
        await setField(
          client,
          { icd: entry.icd, message },
          createModeField("gear", 3, to, { key: moved.key }),
        );
        const { gear, ...rest } = await deploy(entry, dev, stored);
        expect(rest).toEqual(kept);
        expect(gear).toMatchObject({
          name: old.name,
          index: `${dev.name}_1_${index}`,
        });
        expect(gear.key).not.toBe(old.key);
        expect((await client.channels.retrieve(old.key)).name).toBe(`${old.name}_2`);
      },
    );

    it("should keep the channels of a field that the entry reads again after another", async () => {
      const dev = { name: uniqueName("port") };
      const entry = await createModeEntry(
        client,
        createModeField("speed", 1, [1]),
        createModeField("torque", 1, [2]),
        createModeField("gear", 2, [2]),
      );
      const [speed, torque, gear] = entry.messages[0].bindings;
      const stored = {};
      const readBindings = async (...bindings: icd.ReadBinding[]) => {
        entry.messages[0].bindings = bindings;
        return await deploy(entry, dev, stored);
      };
      const first = await readBindings({ ...speed }, { ...torque });
      const second = await readBindings(
        { ...torque, channel: first.torque.key },
        { ...gear },
      );
      expect(second.gear.index).toBe(first.torque.index);
      const third = await readBindings(
        { ...speed },
        { ...torque, channel: second.torque.key },
        { ...gear, channel: second.gear.key },
      );
      expect(third).toEqual({ ...first, ...second });
    });

    it("should reuse the channels of a deploy that failed after its first multiplexor value", async () => {
      const dev = { name: uniqueName("port") };
      const entry = await createModeEntry(
        client,
        createModeField("speed", 1, [1]),
        createModeField("torque", 1, [2]),
      );
      const stored = {};
      const original = client.channels.create.bind(client.channels);
      const create = vi
        .spyOn(client.channels, "create")
        .mockImplementation(async (channels, options) => {
          if (array.toArray(channels).some(({ name }) => name.endsWith("_torque")))
            throw new Error("connection lost");
          return await original(channels, options);
        });
      const failed = structuredClone(entry);
      await expect(ICD.configureEntries(client, [failed], dev, stored)).rejects.toThrow(
        "connection lost",
      );
      create.mockRestore();
      const [made, missing] = failed.messages[0].bindings;
      expect(missing.channel).toBe(0);
      const { speed, torque } = await deploy(entry, dev, stored);
      expect(speed.key).toBe(made.channel);
      // The failed deploy deleted the index that it made for torque.
      expect(torque.index).toBe(`${dev.name}_1_mode_2_time`);
    });

    it("should tell apart the indexes of two messages with one multiplexor name by message", async () => {
      const dev = { name: uniqueName("port") };
      const read = [
        createModeField("speed", 1, [1]),
        createModeField("torque", 1, [2]),
      ];
      const payload = icd.binaryPayloadZ.parse({
        format: "binary",
        fields: [MODE, ...read],
      });
      const { key, messages } = await client.icds.create({
        name: uniqueName("icd"),
        messages: ["engine", "pump"].map((name) => ({
          key: uuid.create(),
          name,
          payload,
        })),
      });
      const bindings = read.map((f) => icd.readBindingZ.parse({ field: f.key }));
      const entry = bus.readEntryZ.parse({
        icd: key,
        messages: messages.map((message) => ({ message: message.key, bindings })),
      });
      await ICD.configureEntries(client, [entry], dev, {});
      const indexes = await Promise.all(
        entry.messages.map(async ({ bindings: [speed] }) => {
          const { index } = await client.channels.retrieve(speed.channel);
          return (await client.channels.retrieve(index)).name;
        }),
      );
      expect(indexes).toEqual([
        `${dev.name}_1_engine_mode_1_time`,
        `${dev.name}_1_pump_mode_1_time`,
      ]);
    });

    it("should split an index that only stored channels hold", async () => {
      const dev = { name: uniqueName("port") };
      const first = createModeField("first", 1);
      const second = createModeField("second", 2);
      const entry = await createModeEntry(
        client,
        first,
        second,
        createModeField("speed", 3, [1]),
        createModeField("torque", 3, [2]),
      );
      const ref = { icd: entry.icd, message: entry.messages[0].message };
      const [one, two, ...added] = entry.messages[0].bindings;
      const stored = {};
      entry.messages[0].bindings = [one, two];
      const before = await deploy(entry, dev, stored);
      for (const [i, field] of [first, second].entries())
        await setField(client, ref, {
          ...field,
          multiplexor: MODE.key,
          multiplexValues: [i + 1],
        });
      entry.messages[0].bindings = added;
      const { speed, torque } = await deploy(entry, dev, stored);
      expect(speed.index).toBe(before.first.index);
      expect(torque.index).toBe(`${dev.name}_1_mode_2_time`);
    });

    it("should keep the channel of a field over a new one of another multiplexor value", async () => {
      const dev = { name: uniqueName("port") };
      const gone = createModeField("gone", 1);
      const entry = await createModeEntry(
        client,
        createModeField("speed", 2, [1]),
        gone,
        createModeField("level", 3),
      );
      const ref = { icd: entry.icd, message: entry.messages[0].message };
      const [speed, ...plain] = entry.messages[0].bindings;
      const stored = {};
      entry.messages[0].bindings = plain;
      const before = await deploy(entry, dev, stored);
      await setField(client, ref, {
        ...gone,
        multiplexor: MODE.key,
        multiplexValues: [1],
      });
      entry.messages[0].bindings = [speed, entry.messages[0].bindings[1]];
      const after = await deploy(entry, dev, stored);
      expect(after.level).toEqual(before.level);
      expect(after.speed.index).toBe(`${dev.name}_1_mode_1_time`);
    });

    it("should refuse a time field before it creates a channel", async () => {
      const dev = { name: uniqueName("port") };
      const speed = createModeField("speed", 1, [1]);
      const entry = await createModeEntry(
        client,
        speed,
        createModeField("torque", 1, [2]),
      );
      entry.messages[0].time = speed.key;
      const stored = {};
      await expect(ICD.configureEntries(client, [entry], dev, stored)).rejects.toThrow(
        "In entry 1, the time field speed must be a timestamp field with no constant default",
      );
      expect(stored).toEqual({});
    });
  });
});
