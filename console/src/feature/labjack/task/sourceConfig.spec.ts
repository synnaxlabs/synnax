// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";

const client = createTestClient();

const createDevice = async (model: "t4" | "t7"): Promise<labjack.device.Device> => {
  const { key } = await client.racks.create({ name: uniqueName("rack") });
  return await client.labjack.devices.create({
    rack: key,
    name: uniqueName("daq"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model,
  });
};

const { addresses } = LabJack.Task.SOURCE_CONFIG;

const retrieve = async (
  device: labjack.device.Device,
  type: string,
  channels: object[],
) => {
  const t = await client.tasks.create({
    name: uniqueName("task"),
    type,
    rack: device.rack,
    config: { device: device.key, channels },
  });
  const listed = await addresses.retrieve(client, device.key, [t]);
  return new Map(listed.map((port) => [`${port.kind} ${port.address}`, port]));
};

describe("SOURCE_CONFIG", () => {
  it("should list every port of the model, the free ones apart", async () => {
    const listed = await retrieve(await createDevice("t7"), "labjack_read", [
      { key: "a", type: "analog", port: "AIN0", channel: 0 },
    ]);
    expect(listed.get("AI AIN0")?.free).toBe(false);
    expect(listed.get("AI AIN1")?.free).toBe(true);
    expect(listed.get("AO DAC0")?.free).toBe(true);
    expect(listed.get("AI AIN48")?.connector).toBe("Mux80 X3");
  });

  it("should hold both ports of a terminal that two kinds share", async () => {
    const listed = await retrieve(await createDevice("t4"), "labjack_read", [
      { key: "a", type: "analog", port: "AIN4", channel: 0 },
    ]);
    expect(listed.get("DI DIO4")).toMatchObject({ terminal: "FIO4", free: false });
    expect(listed.get("DO DIO5")).toMatchObject({ terminal: "FIO5", free: true });
  });

  it("should note the small range of the shared inputs of a T4", async () => {
    const noted = async (model: "t4" | "t7"): Promise<string[]> => {
      const listed = await retrieve(await createDevice(model), "labjack_read", []);
      return [...listed.values()].flatMap((p) => (p.note == null ? [] : [p.address]));
    };
    expect(await noted("t7")).toEqual([]);
    expect(await noted("t4")).toEqual([4, 5, 6, 7, 8, 9, 10, 11].map((n) => `AIN${n}`));
  });

  it.each([
    ["AIN3", "labjack_read", "AI"],
    ["DAC1", "labjack_write", "AO"],
    ["DIO4", "labjack_read", "DI"],
    ["DIO4", "labjack_write", "DO"],
  ])("should give %s in a %s the kind %s", (address, taskType, kind) => {
    expect(addresses.kindOf({ address, taskType })).toBe(kind);
  });
});
