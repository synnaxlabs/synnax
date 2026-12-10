// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, modbus } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createModbusServer } from "@/feature/modbus/testutil";

const client = createTestClient();

const createChannels = async (count: number, dataType = DataType.UINT16) => {
  const index = await client.channels.create({
    name: uniqueName("modbus_time"),
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });
  const channels = await client.channels.create(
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

  describe("freeNames", () => {
    it("should keep a name that no channel holds", async () => {
      const name = uniqueName("modbus_free");
      expect(await Modbus.Task.freeNames(client, [name])).toEqual([name]);
    });

    it("should number a name until no channel holds it with any suffix", async () => {
      const name = uniqueName("modbus_free");
      const index = await client.channels.create({
        name: `${name}_time`,
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });
      await client.channels.create({
        name: `${name}_2`,
        dataType: DataType.UINT16,
        index: index.key,
      });
      expect(await Modbus.Task.freeNames(client, [name], ["", "_time"])).toEqual([
        `${name}_3`,
      ]);
    });
  });

  describe("bind", () => {
    it("should keep the read of another index at the same value", async () => {
      const server = await createModbusServer(client);
      const fast = await createChannels(1);
      const slow = await createChannels(1);
      const ch = holdingRead(3);
      await Modbus.Task.bind(client, server, {
        reads: [
          {
            location: Modbus.Task.readLocation(ch),
            index: fast.index,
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
              index: slow.index,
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
      expect(Modbus.Task.readChannel(stored, ch, fast.index)).toBe(fast.channels[0]);
      expect(Modbus.Task.readChannel(stored, ch, slow.index)).toBe(slow.channels[0]);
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
