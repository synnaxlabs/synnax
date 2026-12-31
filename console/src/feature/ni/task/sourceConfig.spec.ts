// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createNIDevice, createTypedNIDevice } from "@/feature/ni/task/testutil";

const client = createTestClient();

const { addresses } = NI.Task.SOURCE_CONFIG;

const retrieve = async (device: string, tasks: task.Task[]) => {
  const listed = await addresses?.retrieve(client, device, tasks);
  if (listed == null) throw new Error("the source lists no ports");
  return new Map(listed.map((port) => [`${port.kind} ${port.address}`, port]));
};

describe("SOURCE_CONFIG", () => {
  it("should list the ports that the last scan found, the free ones apart", async () => {
    const { key: rack } = await client.racks.create({ name: uniqueName("rack") });
    const device = await createTypedNIDevice(client, rack);
    const read = await client.tasks.create({
      name: uniqueName("read"),
      type: "ni_analog_read",
      rack,
      config: {
        channels: [
          {
            key: "a",
            type: "ai_voltage",
            device: device.key,
            port: 3,
            terminalConfig: "RSE",
          },
        ],
      },
    });
    const listed = await retrieve(device.key, [read]);
    expect(listed.get("ai ai3")?.free).toBe(false);
    expect(listed.get("ai ai4")?.free).toBe(true);
    expect(listed.get("ao ao1")?.free).toBe(true);
    expect(listed.get("ctr ctr3")?.free).toBe(true);
    expect(listed.get("input port1/line7")?.free).toBe(true);
    expect(listed.get("output port1/line7")?.free).toBe(true);
  });

  it("should not know the ports before a scan", async () => {
    const { key } = await createNIDevice(client);
    expect(await addresses?.retrieve(client, key, [])).toBeUndefined();
  });

  it.each([
    ["ai0", "ni_analog_read", "ai"],
    ["ao0", "ni_analog_write", "ao"],
    ["ctr0", "ni_counter_read", "ctr"],
    ["port0/line1", "ni_digital_read", "input"],
    ["port0/line1", "ni_digital_write", "output"],
  ])("should give %s in a %s the kind %s", (address, taskType, kind) => {
    expect(addresses?.kindOf({ address, taskType })).toBe(kind);
  });
});
