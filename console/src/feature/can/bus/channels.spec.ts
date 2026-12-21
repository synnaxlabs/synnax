// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";

const client = createTestClient();

const createChannels = async (count: number): Promise<channel.Key[]> =>
  (
    await client.channels.create(
      Array.from({ length: count }, () => ({
        name: id.create(),
        dataType: "float64",
        virtual: true,
      })),
    )
  ).map(({ key }) => key);

describe("CAN.Bus.CHANNELS", async () => {
  const rack = await createBusRack(client);

  it("should retrieve the name, rack, and channels of a bus", async () => {
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    expect(holder).toEqual({
      key: bus.key,
      name: bus.name,
      rack: rack.key,
      read: {},
      write: {},
    });
  });

  it("should store the channels that a deploy made", async () => {
    const [index] = (
      await client.channels.create([
        { name: id.create(), dataType: "timestamp", isIndex: true },
      ])
    ).map(({ key }) => key);
    const [field, command] = await createChannels(2);
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    const before = { read: holder.read, write: holder.write };
    await CAN.Bus.CHANNELS.store(
      client,
      {
        ...holder,
        read: { "e#m": { index, channels: { "/a_b": field } } },
        write: { "t#f": command },
      },
      before,
    );
    const stored = await client.can.buses.retrieve({ key: bus.key });
    // The record stores no index: each channel holds its own.
    expect(stored.reads).toEqual({ "e#m": { channels: { "/a_b": field } } });
    expect(stored.writes).toEqual({ "t#f": { channel: command } });
    expect(CAN.Bus.CHANNELS.of(stored)).toEqual({
      read: stored.reads,
      write: { "t#f": command },
    });
  });

  it("should keep the channels that a concurrent deploy stored", async () => {
    const [other, mine] = await createChannels(2);
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    const before = { read: holder.read, write: holder.write };
    await CAN.Bus.CHANNELS.store(client, { ...holder, write: { other } }, before);
    await CAN.Bus.CHANNELS.store(client, { ...holder, write: { mine } }, before);
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored.writes).toEqual({
      other: { channel: other },
      mine: { channel: mine },
    });
  });

  it("should keep the channels of deploys that store at once", async () => {
    const keys = await createChannels(4);
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    const before = { read: holder.read, write: holder.write };
    await Promise.all(
      keys.map(
        async (k) =>
          await CAN.Bus.CHANNELS.store(
            client,
            { ...holder, write: { [k]: k } },
            before,
          ),
      ),
    );
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored.writes).toEqual(
      Object.fromEntries(keys.map((k) => [k, { channel: k }])),
    );
  });

  it("should keep the channels of a read and a write deploy saved together", async () => {
    const [index, field, command] = await createChannels(3);
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    const before = { read: holder.read, write: holder.write };
    const read = { "e#m": { index, channels: { "/a": field } } };
    await Promise.all([
      CAN.Bus.CHANNELS.store(client, { ...holder, read }, before),
      CAN.Bus.CHANNELS.store(client, { ...holder, write: { "t#f": command } }, before),
    ]);
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored.reads).toEqual({ "e#m": { channels: { "/a": field } } });
    expect(stored.writes).toEqual({ "t#f": { channel: command } });
  });

  it("should remove a channel that a deploy dropped", async () => {
    const [a, b] = await createChannels(2);
    const bus = await createBus(client, rack.key);
    const holder = await CAN.Bus.CHANNELS.retrieve(client, bus.key);
    await CAN.Bus.CHANNELS.store(
      client,
      { ...holder, write: { a, b } },
      { read: {}, write: {} },
    );
    await CAN.Bus.CHANNELS.store(
      client,
      { ...holder, write: { a } },
      { read: {}, write: { a, b } },
    );
    const stored = await client.can.buses.retrieve({ key: bus.key });
    expect(stored.writes).toEqual({ a: { channel: a } });
  });
});
