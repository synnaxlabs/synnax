// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { unique } from "@synnaxlabs/x";
import type { z } from "zod";

import { Device } from "@/feature/ni/device";
import { Device as PlatformDevice } from "@/platform/device";
import { Task } from "@/platform/task";

/**
 * Checks the devices that the channels of a task use before it deploys.
 *
 * @param hardwareZ - Returns the check of the config against the ports of the devices.
 */
export const checkDevices = async (
  client: Synnax,
  config: { channels: { device?: string }[] },
  hardwareZ: (devices: Device.View[]) => z.ZodType,
): Promise<void> => {
  const keys = unique.unique(
    config.channels.map((c) => c.device).filter((key) => key != null),
  );
  if (keys.length === 0) throw new Error("No devices selected");
  const devices = await Device.retrieveViews(client, keys);
  PlatformDevice.checkFound(keys, devices);
  Task.assertPasses(hardwareZ(devices), config);
  devices.forEach(({ name, identifier }) =>
    PlatformDevice.checkConfigured({ name, configured: identifier != null }),
  );
};
