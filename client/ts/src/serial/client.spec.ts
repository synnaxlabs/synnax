// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import type { rack } from "@/rack";
import {
  createListPortsReply,
  createSerialScanDriver,
  createTestClient,
  type DriverReply,
  type StandInDriver,
} from "@/testutil";

const client = createTestClient();

interface Driver extends StandInDriver {
  /** The key of the rack of the Driver. */
  rack: rack.Key;
}

/** Stands in for the Driver of a new running rack that answers with the reply. */
const createDriver = async (reply: DriverReply): Promise<Driver> => {
  const r = await client.racks.create({
    name: `serial-scan-${id.create()}`,
    status: {
      variant: "success",
      message: "Driver running",
      details: { running: true },
    },
  });
  return { rack: r.key, ...(await createSerialScanDriver(client, r, reply)) };
};

describe("serial.Client", () => {
  describe("listPorts", () => {
    it("should list the ports that the Driver finds", async () => {
      const found = [
        { path: "/dev/ttyS0" },
        { path: "/dev/ttyUSB0", description: "FT232R USB UART" },
      ];
      const driver = await createDriver(createListPortsReply(found));
      const [ports] = await Promise.all([
        client.serial.listPorts(driver.rack),
        driver.answered,
      ]);
      expect(ports).toEqual(found);
    });

    it("should list no ports when the Driver finds none", async () => {
      const driver = await createDriver(createListPortsReply([]));
      const [ports] = await Promise.all([
        client.serial.listPorts(driver.rack),
        driver.answered,
      ]);
      expect(ports).toEqual([]);
    });

    it("should throw the reason when the Driver cannot list its ports", async () => {
      const driver = await createDriver({
        variant: "error",
        message: "Failed to list serial ports",
        description: "failed to list serial ports: Permission denied",
      });
      await expect(client.serial.listPorts(driver.rack)).rejects.toMatchObject({
        message: "Failed to list serial ports",
        description: "failed to list serial ports: Permission denied",
      });
      await driver.answered;
    });

    it("should throw a NotFoundError when the rack has no serial scan task", async () => {
      const r = await client.racks.create({ name: `no-serial-${id.create()}` });
      await expect(client.serial.listPorts(r.key)).rejects.toThrow(NotFoundError);
    });
  });
});
