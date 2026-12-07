// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, Synnax } from "@synnaxlabs/client";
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
