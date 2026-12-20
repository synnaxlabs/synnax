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
  createCANScanDriver,
  createListInterfacesReply,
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
    name: `can-scan-${id.create()}`,
    status: {
      variant: "success",
      message: "Driver running",
      details: { running: true },
    },
  });
  return { rack: r.key, ...(await createCANScanDriver(client, r, reply)) };
};

describe("can.Client", () => {
  describe("listInterfaces", () => {
    it("should list the interfaces that the Driver finds", async () => {
      const found = [
        {
          adapter: { backend: "socketcan", interface: "can0" },
          product: "PCAN-USB FD",
          serial: "0042",
        },
        { adapter: { backend: "socketcan", interface: "vcan0" } },
      ] as const;
      const driver = await createDriver(createListInterfacesReply([...found]));
      const [listing] = await Promise.all([
        client.can.listInterfaces(driver.rack),
        driver.answered,
      ]);
      expect(listing).toEqual({ interfaces: found, failures: [] });
    });

    it("should list the interfaces beside the failures of the other backends", async () => {
      const found = [
        {
          adapter: {
            backend: "gs_usb",
            serial: "0042002F3033510D35323839",
            interface: 0,
          },
          product: "candleLight USB to CAN adapter",
          serial: "0042002F3033510D35323839",
        },
      ] as const;
      const failures = [{ backend: "kvaser", message: "CANlib is missing." }] as const;
      const driver = await createDriver(
        createListInterfacesReply([...found], [...failures]),
      );
      const [listing] = await Promise.all([
        client.can.listInterfaces(driver.rack),
        driver.answered,
      ]);
      expect(listing).toEqual({ interfaces: found, failures });
    });

    it("should list no interfaces when the Driver finds none", async () => {
      const driver = await createDriver(createListInterfacesReply([]));
      const [listing] = await Promise.all([
        client.can.listInterfaces(driver.rack),
        driver.answered,
      ]);
      expect(listing).toEqual({ interfaces: [], failures: [] });
    });

    it("should throw the reason when the Driver does not take the command", async () => {
      const driver = await createDriver({
        variant: "error",
        message: "Unknown command",
        description: "The CAN scan task has no such command.",
      });
      await expect(client.can.listInterfaces(driver.rack)).rejects.toMatchObject({
        message: "Unknown command",
        description: "The CAN scan task has no such command.",
      });
      await driver.answered;
    });

    it("should throw a NotFoundError when the rack has no CAN scan task", async () => {
      const r = await client.racks.create({ name: `no-can-${id.create()}` });
      await expect(client.can.listInterfaces(r.key)).rejects.toThrow(NotFoundError);
    });
  });
});
