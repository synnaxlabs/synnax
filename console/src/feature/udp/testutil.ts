// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, rack, Synnax, udp } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Device } from "@/feature/udp/device";
import { createTestDevice } from "@/platform/device/testutil";

/** Creates a configured UDP device on the live Core. */
export const createUDPDevice = async (client: Synnax): Promise<device.Device> =>
  await createTestDevice(
    client,
    {
      name: uniqueName("udp"),
      make: Device.MAKE,
      model: Device.MAKE,
      properties: { ...Device.ZERO_PROPERTIES, localPort: 5032 },
    },
    Device.SCHEMAS,
  );

/** Creates a rack that runs the UDP integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("udp_rack"),
    integrations: [Device.INTEGRATION_KEY],
  });

/** Creates a typed UDP socket on the live Core. */
export const createTypedSocket = async (
  client: Synnax,
  rack: rack.Key,
): Promise<udp.socket.Socket> =>
  await client.udp.sockets.create({
    rack,
    name: uniqueName("udp_socket"),
    local: { port: 5032 },
  });
