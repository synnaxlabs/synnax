// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can } from "@/can";
import type Synnax from "@/client";
import type { rack } from "@/rack";
import {
  createScanDriver,
  type DriverReply,
  type StandInDriver,
} from "@/testutil/driver";

/**
 * Stands in for the Driver of the rack. It creates the CAN scan task of the rack, then
 * answers the next list interfaces command of that task with the reply. A command of
 * another type gets no answer.
 */
export const createCANScanDriver = async (
  client: Synnax,
  r: rack.Rack,
  reply: DriverReply,
): Promise<StandInDriver> =>
  await createScanDriver(client, {
    rack: r,
    name: "CAN Scanner",
    type: "can_scan",
    command: "list_interfaces",
    reply,
  });

/**
 * Creates the reply of a Driver that lists the interfaces.
 * @param interfaces - The interfaces that the Driver finds.
 * @param failures - Why its backends could not list others.
 */
export const createListInterfacesReply = (
  interfaces: can.Interface[],
  failures: can.ListFailure[] = [],
): DriverReply => ({
  variant: failures.length > 0 ? "warning" : "success",
  message:
    failures.length > 0 ? "Failed to list all CAN interfaces" : "Listed CAN interfaces",
  description: failures.map((f) => f.message).join("\n"),
  data: { interfaces, failures },
});
