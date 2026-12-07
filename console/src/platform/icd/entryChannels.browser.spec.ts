// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bus, icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { array } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { ICD } from "@/platform/icd";
import { createEntry } from "@/platform/icd/testutil";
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
});
