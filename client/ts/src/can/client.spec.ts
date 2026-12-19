// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, id, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError } from "@/index";
import type { rack } from "@/rack";
import type { status } from "@/status";
import { task } from "@/task";
import { createTestClient } from "@/testutil";

const client = createTestClient();

interface Reply {
  variant: status.Variant;
  message: string;
  description?: string;
  data?: unknown;
}

interface Driver {
  /** rack is the key of the rack of the Driver. */
  rack: rack.Key;
  /** answered resolves once the Driver answers. */
  answered: Promise<void>;
}

/**
 * Stands in for the Driver of a new rack: it answers the next list interfaces command
 * of the CAN scan task on the rack with reply. A command of another type gets no
 * answer.
 */
const createDriver = async (reply: Reply): Promise<Driver> => {
  const r = await client.racks.create({
    name: `can-scan-${id.create()}`,
    status: {
      variant: "success",
      message: "Driver running",
      details: { running: true },
    },
  });
  const t = await r.createTask({
    name: "CAN Scanner",
    type: "can_scan",
    config: {},
    internal: true,
  });
  const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
  onTestFinished(() => streamer.close());
  const answer = async (): Promise<void> => {
    while (true) {
      const fr = await streamer.read();
      const cmd = fr
        .get(task.COMMAND_CHANNEL_NAME)
        .toStrings()
        .map((s) => binary.JSON_CODEC.decodeString(s, task.commandZ))
        .find((c) => c.task === t.key && c.type === "list_interfaces");
      if (cmd == null) continue;
      await client.statuses.set({
        owner: task.resourceID(t.key),
        name: t.name,
        variant: reply.variant,
        message: reply.message,
        description: reply.description ?? "",
        time: TimeStamp.now(),
        details: {
          running: true,
          cmd: cmd.key,
          configHash: "",
          rack: r.key,
          data: reply.data,
        },
      });
      return;
    }
  };
  return { rack: r.key, answered: answer() };
};

describe("can.Client", () => {
  describe("listInterfaces", () => {
    it("should list the interfaces that the Driver finds", async () => {
      const driver = await createDriver({
        variant: "success",
        message: "Listed CAN interfaces",
        data: {
          interfaces: [
            {
              adapter: { backend: "socketcan", interface: "can0" },
              product: "PCAN-USB FD",
              serial: "0042",
            },
            { adapter: { backend: "socketcan", interface: "vcan0" } },
          ],
        },
      });
      const [interfaces] = await Promise.all([
        client.can.listInterfaces(driver.rack),
        driver.answered,
      ]);
      expect(interfaces).toEqual([
        {
          adapter: { backend: "socketcan", interface: "can0" },
          product: "PCAN-USB FD",
          serial: "0042",
        },
        { adapter: { backend: "socketcan", interface: "vcan0" } },
      ]);
    });

    it("should list no interfaces when the Driver finds none", async () => {
      const driver = await createDriver({
        variant: "success",
        message: "Listed CAN interfaces",
        data: { interfaces: [] },
      });
      const [interfaces] = await Promise.all([
        client.can.listInterfaces(driver.rack),
        driver.answered,
      ]);
      expect(interfaces).toEqual([]);
    });

    it("should throw the reason when the Driver fails to list the interfaces", async () => {
      const driver = await createDriver({
        variant: "error",
        message: "Failed to list CAN interfaces",
        description: "failed to list the network interfaces: Permission denied",
      });
      await expect(client.can.listInterfaces(driver.rack)).rejects.toMatchObject({
        message: "Failed to list CAN interfaces",
        description: "failed to list the network interfaces: Permission denied",
      });
      await driver.answered;
    });

    it("should throw a NotFoundError when the rack has no CAN scan task", async () => {
      const r = await client.racks.create({ name: `no-can-${id.create()}` });
      await expect(client.can.listInterfaces(r.key)).rejects.toThrow(NotFoundError);
    });
  });
});
