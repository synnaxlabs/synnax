// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type device, type rack, serial, type Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Device } from "@/feature/serial/device";
import { createTestDevice } from "@/platform/device/testutil";

/** Creates a configured serial device on the live Core. */
export const createSerialDevice = async (client: Synnax): Promise<device.Device> =>
  await createTestDevice(
    client,
    {
      name: uniqueName("serial"),
      make: Device.MAKE,
      model: Device.MAKE,
      properties: { ...Device.ZERO_PROPERTIES, port: "/dev/ttyUSB0" },
    },
    Device.SCHEMAS,
  );

/** Creates a rack that runs the serial integration on the live Core. */
export const createPortRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("serial_rack"),
    integrations: [Device.INTEGRATION_KEY],
  });

/** Creates a typed serial port on the live Core. */
export const createPort = async (
  client: Synnax,
  rack: rack.Key,
): Promise<serial.port.Port> =>
  await client.serial.ports.create({
    rack,
    name: uniqueName("serial_port"),
    path: "/dev/ttyUSB0",
    line: serial.port.lineZ.parse({}),
  });
