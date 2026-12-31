// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { Device } from "@/platform/device";

const FIO: Device.PortBank = { prefix: "FIO", numbers: [0, 1, 2, 3] };
const DAC: Device.PortBank = { prefix: "DAC", numbers: [0, 1] };

describe("ports", () => {
  describe("countPorts", () => {
    it("should count the used ports that the device has", () => {
      const used = new Set(["FIO1", "DAC0", "AIN5"]);
      expect(Device.countPorts({ banks: [FIO, DAC], used })).toEqual({
        used: 2,
        total: 6,
      });
    });
    it("should count nothing on a device with no ports", () => {
      expect(Device.countPorts({ banks: [], used: new Set(["FIO1"]) })).toEqual({
        used: 0,
        total: 0,
      });
    });
  });

  describe("freePorts", () => {
    it("should keep the free ports of each bank and its connector", () => {
      const mux: Device.PortBank = {
        prefix: "AIN",
        numbers: [48, 49],
        connector: "Mux80 X3",
      };
      const used = new Set(["FIO1", "FIO2", "AIN48"]);
      expect(Device.freePorts({ banks: [FIO, mux], used })).toEqual([
        { prefix: "FIO", numbers: [0, 3] },
        { prefix: "AIN", numbers: [49], connector: "Mux80 X3" },
      ]);
    });
    it("should leave out a bank with no free port", () => {
      const used = new Set(["DAC0", "DAC1"]);
      expect(Device.freePorts({ banks: [DAC, FIO], used })).toEqual([FIO]);
    });
  });

  describe("formatBank", () => {
    it.each([
      [[4], "FIO4"],
      [[4, 5], "FIO4–5"],
      [[0, 1, 2, 3], "FIO0–3"],
      [[1, 4, 5, 6, 9], "FIO1, 4–6, 9"],
      [[9, 1, 0], "FIO0–1, 9"],
    ])("should shorten the numbers %j", (numbers, expected) => {
      expect(Device.formatBank({ prefix: "FIO", numbers })).toBe(expected);
    });
  });

  describe("readUsedPorts", () => {
    const schema = z.object({ channels: z.object({ port: z.string() }).array() });
    const readers = {
      read: Device.createReadPorts(schema, ({ port }) => [port]),
      pair: Device.createReadPorts(schema, ({ port }) => [port, `${port}-`]),
    };
    const configOf = (...ports: string[]) => ({
      channels: ports.map((port) => ({ port })),
    });

    it("should collect the ports of every task", () => {
      const used = Device.readUsedPorts(
        [
          { type: "read", config: configOf("A", "B") },
          { type: "pair", config: configOf("B") },
        ],
        readers,
      );
      expect(used).toEqual(new Set(["A", "B", "B-"]));
    });
    it("should find no port in use without tasks", () => {
      expect(Device.readUsedPorts([], readers)).toEqual(new Set());
    });
    it("should not answer for a task type with no reader", () => {
      const tasks = [
        { type: "read", config: configOf("A") },
        { type: "other", config: configOf("B") },
      ];
      expect(Device.readUsedPorts(tasks, readers)).toBeNull();
    });
    it("should not answer for a config that does not fit the schema", () => {
      const tasks = [{ type: "read", config: { channels: "A" } }];
      expect(Device.readUsedPorts(tasks, readers)).toBeNull();
    });
  });
});
