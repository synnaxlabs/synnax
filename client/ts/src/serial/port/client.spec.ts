// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import { serial } from "@/serial";
import { createTestClient } from "@/testutil";

const client = createTestClient();

describe("Serial port", async () => {
  const rack = await client.racks.create({ name: "serial-port-test" });
  const createNew = (name = "Scale"): serial.port.New => ({
    rack: rack.key,
    name,
    path: "/dev/ttyUSB0",
    line: { baudRate: 9600 },
  });
  const create = async (name?: string): Promise<serial.port.Port> =>
    await client.serial.ports.create(createNew(name));

  describe("create", () => {
    it("should mint a key and store the port", async () => {
      const s = await create();
      expect(s.key).not.toBe("");
      expect(await client.serial.ports.retrieve({ key: s.key })).toEqual(s);
    });

    it("should create several ports", async () => {
      const ports = await client.serial.ports.create([createNew("A"), createNew("B")]);
      expect(ports.map((s) => s.name)).toEqual(["A", "B"]);
    });
  });

  describe("retrieve", () => {
    it("should include the status of the port", async () => {
      const s = await create();
      const retrieved = await client.serial.ports.retrieve({
        key: s.key,
        includeStatus: true,
      });
      expect(retrieved.status?.owner).toEqual(serial.port.resourceID(s.key));
    });

    it("should filter ports by rack", async () => {
      const s = await create();
      const ports = await client.serial.ports.retrieve({ rack: rack.key });
      expect(ports.map(({ key }) => key)).toContain(s.key);
    });

    it("should throw a NotFoundError for a missing port", async () => {
      await expect(client.serial.ports.retrieve({ key: uuid.create() })).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("dispatch", () => {
    it("should apply the actions and keep the other fields", async () => {
      const s = await create();
      await client.serial.ports.dispatch(s.key, [
        serial.port.set({ path: ["name"], value: "Renamed" }),
        serial.port.set({ path: ["line", "baud_rate"], value: 115200 }),
      ]);
      const retrieved = await client.serial.ports.retrieve({ key: s.key });
      expect(retrieved.name).toBe("Renamed");
      expect(retrieved.line.baudRate).toBe(115200);
      expect(retrieved.path).toBe("/dev/ttyUSB0");
      expect(retrieved.rack).toBe(rack.key);
    });

    it("should throw a NotFoundError for a missing port", async () => {
      await expect(
        client.serial.ports.dispatch(
          uuid.create(),
          serial.port.set({ path: ["name"], value: "Missing" }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the port", async () => {
      const s = await create();
      await client.serial.ports.delete(s.key);
      await expect(client.serial.ports.retrieve({ key: s.key })).rejects.toThrow(
        NotFoundError,
      );
    });
  });
});
