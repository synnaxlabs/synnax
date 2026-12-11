// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can, device, rack, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Device } from "@/feature/can/device";
import { createTestDevice } from "@/platform/device/testutil";

/** Creates a configured CAN device on the live Core. */
export const createCANDevice = async (client: Synnax): Promise<device.Device> =>
  await createTestDevice(
    client,
    {
      name: uniqueName("can"),
      make: Device.MAKE,
      model: Device.MAKE,
      properties: { ...Device.ZERO_PROPERTIES, port: "can0" },
    },
    Device.SCHEMAS,
  );

/** Creates a rack that runs the CAN integration on the live Core. */
export const createBusRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("can_rack"),
    integrations: [Device.INTEGRATION_KEY],
  });

/** Creates a typed CAN bus on the live Core. */
export const createBus = async (client: Synnax, rack: rack.Key): Promise<can.bus.Bus> =>
  await client.can.buses.create({
    rack,
    name: uniqueName("can_bus"),
    interface: "can0",
  });
