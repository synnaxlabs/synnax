// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, modbus } from "@synnaxlabs/client";
import {
  createOldChannels,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createModbusServer } from "@/feature/modbus/testutil";

const client = createTestClient();

const createChannels = async (count: number, dataType = DataType.UINT16) => {
  const [index] = await createOldChannels(client, [
    {
      name: uniqueName("modbus_time"),
      dataType: DataType.TIMESTAMP,
      isIndex: true,
    },
  ]);
  const channels = await createOldChannels(
    client,
    Array.from({ length: count }, () => ({
      name: uniqueName("modbus"),
      dataType,
      index: index.key,
    })),
  );
  return { index: index.key, channels: channels.map(({ key }) => key) };
};

const holdingRead = (address: number) =>
  modbus.holdingRegisterReadChannelZ.parse({ type: "holding_register", address });

const holdingWrite = (address: number, dataType = "uint16") =>
  modbus.holdingRegisterWriteChannelZ.parse({
    type: "holding_register",
    address,
    dataType,
  });

const bitWrite = (address: number, bit: number) =>
  modbus.holdingRegisterBitWriteChannelZ.parse({
    type: "holding_register_bit",
    address,
    bit,
  });

describe("Modbus task bindings", () => {
  describe("readLocation", () => {
    it("should read a register bit as a bit value of its table", () => {
      expect(
        Modbus.Task.readLocation(
          modbus.inputRegisterBitReadChannelZ.parse({
            type: "input_register_bit",
            address: 4,
            bit: 9,
          }),
        ),
      ).toEqual({
        table: "input_register",
        address: 4,
        value: { type: "bit", bit: 9 },
      });
    });

    it("should read a coil with no value", () => {
      expect(
        Modbus.Task.readLocation(
          modbus.coilReadChannelZ.parse({ type: "coil", address: 2 }),
        ),
      ).toEqual({ table: "coil", address: 2 });
    });
  });

  describe("writeLocation", () => {
    it("should write a holding register bit as a bit value", () => {
      expect(Modbus.Task.writeLocation(bitWrite(7, 3))).toEqual({
        table: "holding_register",
        address: 7,
        value: { type: "bit", bit: 3 },
      });
    });
  });

  describe("heldBy", () => {
    const entry = (key: string, channel: number) => ({
      ...holdingRead(0),
      key,
      channel,
    });

    it("should hold a key that another channel holds", () => {
      const held = Modbus.Task.heldBy([entry("a", 5)]);
      expect(held(entry("b", 0), 5)).toBe(true);
    });

    it("should hold a key that the entry and another channel both hold", () => {
      const held = Modbus.Task.heldBy([entry("a", 5), entry("b", 5)]);
      expect(held(entry("b", 5), 5)).toBe(true);
    });

    it("should not hold a key that only the entry holds", () => {
      const held = Modbus.Task.heldBy([entry("a", 5), entry("b", 6)]);
      expect(held(entry("a", 5), 5)).toBe(false);
      expect(held(entry("a", 5), 0)).toBe(false);
    });
  });

  describe("bind", () => {
    it("should keep the read of another channel at the same value", async () => {
      const server = await createModbusServer(client);
      const fast = await createChannels(1);
      const slow = await createChannels(1);
      const ch = holdingRead(3);
      await Modbus.Task.bind(client, server, {
        reads: [
          {
            location: Modbus.Task.readLocation(ch),
            channel: fast.channels[0],
          },
        ],
      });
      await Modbus.Task.bind(
        client,
        await client.modbus.servers.retrieve({ key: server.key }),
        {
          reads: [
            {
              location: Modbus.Task.readLocation(ch),
              channel: slow.channels[0],
            },
          ],
        },
      );
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.reads.map(({ channel }) => channel)).toEqual([
        fast.channels[0],
        slow.channels[0],
      ]);
      expect(Modbus.Task.readChannels(stored, ch)).toEqual([
        fast.channels[0],
        slow.channels[0],
      ]);
    });

    it("should keep a read of the same index whose channel the caller cannot retrieve", async () => {
      const server = await createModbusServer(client);
      const {
        channels: [hidden, own],
      } = await createChannels(2);
      const location = Modbus.Task.readLocation(holdingRead(3));
      await Modbus.Task.bind(client, server, {
        reads: [{ location, channel: hidden }],
      });
      const restricted = await createTestClientWithPolicy(client, [
        { name: "own", objects: [channel.resourceID(own)], actions: ["retrieve"] },
        {
          name: "server",
          objects: [modbus.server.resourceID(server.key)],
          actions: ["retrieve", "update"],
        },
      ]);
      try {
        await Modbus.Task.bind(
          restricted,
          await client.modbus.servers.retrieve({ key: server.key }),
          { reads: [{ location, channel: own }] },
        );
      } finally {
        await restricted.close();
      }
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.reads.map((r) => r.channel)).toEqual([hidden, own]);
    });

    it("should keep the read of another virtual channel at the same value", async () => {
      const server = await createModbusServer(client);
      const [first, second] = await client.channels.create([
        { name: uniqueName("modbus"), dataType: DataType.UINT16, virtual: true },
        { name: uniqueName("modbus"), dataType: DataType.UINT16, virtual: true },
      ]);
      const location = Modbus.Task.readLocation(holdingRead(3));
      await Modbus.Task.bind(client, server, {
        reads: [{ location, channel: first.key }],
      });
      await Modbus.Task.bind(
        client,
        await client.modbus.servers.retrieve({ key: server.key }),
        { reads: [{ location, channel: second.key }] },
      );
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.reads.map((r) => r.channel)).toEqual([first.key, second.key]);
    });

    it("should keep the bindings of two deploys that hold stale copies", async () => {
      const server = await createModbusServer(client);
      const { channels } = await createChannels(4);
      const bindings = (address: number, read: number, write: number) => ({
        reads: [
          {
            location: Modbus.Task.readLocation(holdingRead(address)),
            channel: read,
          },
        ],
        writes: [
          {
            location: Modbus.Task.writeLocation(holdingWrite(address)),
            channel: write,
          },
        ],
      });
      await Modbus.Task.bind(client, server, bindings(1, channels[0], channels[1]));
      await Modbus.Task.bind(client, server, bindings(2, channels[2], channels[3]));
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.reads.map(({ channel }) => channel)).toEqual([
        channels[0],
        channels[2],
      ]);
      expect(stored.writes.map(({ channel }) => channel)).toEqual([
        channels[1],
        channels[3],
      ]);
    });

    it("should refuse a stale deploy that binds a value another deploy bound", async () => {
      const server = await createModbusServer(client);
      const { channels } = await createChannels(2);
      const location = Modbus.Task.writeLocation(holdingWrite(3));
      await Modbus.Task.bind(client, server, {
        writes: [{ location, channel: channels[0] }],
      });
      await expect(
        Modbus.Task.bind(client, server, {
          writes: [{ location, channel: channels[1] }],
        }),
      ).rejects.toThrow("sets an address that another write sets");
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.writes.map(({ channel }) => channel)).toEqual([channels[0]]);
    });

    it("should refuse a stale deploy that binds a channel another deploy bound", async () => {
      const server = await createModbusServer(client);
      const { channels } = await createChannels(1);
      const write = (address: number) => ({
        location: Modbus.Task.writeLocation(holdingWrite(address)),
        channel: channels[0],
      });
      await Modbus.Task.bind(client, server, { writes: [write(1)] });
      await expect(
        Modbus.Task.bind(client, server, { writes: [write(2)] }),
      ).rejects.toThrow("must be unique");
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.writes.map(({ location }) => location.address)).toEqual([1]);
    });

    it("should keep a write that moved when a stale deploy takes its old address", async () => {
      const { key } = await createModbusServer(client);
      const { channels } = await createChannels(2);
      const write = (channel: number, address: number) => ({
        writes: [
          { location: Modbus.Task.writeLocation(holdingWrite(address)), channel },
        ],
      });
      const retrieve = async () => await client.modbus.servers.retrieve({ key });
      await Modbus.Task.bind(client, await retrieve(), write(channels[0], 1));
      const stale = await retrieve();
      await Modbus.Task.bind(client, stale, write(channels[0], 2));
      await Modbus.Task.bind(client, stale, write(channels[1], 1));
      const { writes } = await retrieve();
      expect(
        writes.map(({ channel, location }) => [channel, location.address]),
      ).toEqual([
        [channels[0], 2],
        [channels[1], 1],
      ]);
    });

    it("should replace each write that sets an address of the new write", async () => {
      const server = await createModbusServer(client);
      const { channels } = await createChannels(4, DataType.FLOAT32);
      const writes = [
        holdingWrite(20, "float32"),
        holdingWrite(21),
        bitWrite(21, 0),
        bitWrite(21, 1),
      ];
      for (const [i, ch] of writes.entries())
        await Modbus.Task.bind(
          client,
          await client.modbus.servers.retrieve({ key: server.key }),
          {
            writes: [{ location: Modbus.Task.writeLocation(ch), channel: channels[i] }],
          },
        );
      const stored = await client.modbus.servers.retrieve({ key: server.key });
      expect(stored.writes.map(({ channel }) => channel)).toEqual([
        channels[2],
        channels[3],
      ]);
      expect(Modbus.Task.commandChannel(stored, bitWrite(21, 1))).toBe(channels[3]);
      expect(Modbus.Task.commandChannel(stored, holdingWrite(20, "float32"))).toBe(0);
    });
  });
});
