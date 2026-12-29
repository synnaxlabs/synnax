// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type Synnax from "@/client";
import type { rack } from "@/rack";
import type { serial } from "@/serial";
import {
  createScanDriver,
  type DriverReply,
  type StandInDriver,
} from "@/testutil/driver";

/**
 * Stands in for the Driver of the rack. It creates the serial scan task of the rack,
 * then answers the next list ports command of that task with the reply. A command of
 * another type gets no answer.
 */
export const createSerialScanDriver = async (
  client: Synnax,
  r: rack.Rack,
  reply: DriverReply,
): Promise<StandInDriver> =>
  await createScanDriver(client, {
    rack: r,
    name: "Serial Scanner",
    type: "serial_scan",
    command: "list_ports",
    reply,
  });

/**
 * Creates the reply of a Driver that lists the ports.
 * @param ports - The ports that the Driver finds.
 */
export const createListPortsReply = (ports: serial.ListedPort[]): DriverReply => ({
  variant: "success",
  message: "Listed serial ports",
  data: { ports },
});
