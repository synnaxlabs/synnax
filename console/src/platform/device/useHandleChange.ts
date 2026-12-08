// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { device, rack, Synnax as Client } from "@synnaxlabs/client";
import type { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { deep, primitive } from "@synnaxlabs/x";

const path = deep.path<{ rack: number }>();

/** The fields of a selected device that a task form reads. */
export interface Selected {
  rack: rack.Key;
  configured: boolean;
}

/** Reads the fields of the device with the key that a task form reads. */
export type RetrieveSelected = (client: Client, key: device.Key) => Promise<Selected>;

/** Reads a device from the generic device table. */
const retrieveGeneric: RetrieveSelected = async (client, key) =>
  await client.devices.retrieve({ key });

/**
 * Returns what a task form runs after its device changes: it sets the task's rack to
 * the device's rack, and calls onConfigure when the device is not configured. A read
 * that ends after the form's device at devicePath no longer equals the key does
 * nothing.
 */
export const useHandleChange = (
  onConfigure: (key: device.Key) => void,
  devicePath: deep.Target<device.Key | undefined>,
  retrieve: RetrieveSelected = retrieveGeneric,
): ((key: device.Key, ctx: Form.ContextValue) => void) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  return (key, { get, set }) => {
    if (client == null || primitive.isZero(key)) return;
    handleError(async () => {
      const { configured, rack } = await retrieve(client, key);
      if (get(devicePath, { optional: true })?.value !== key) return;
      set(path.rack, rack);
      if (!configured) onConfigure(key);
    }, "Failed to retrieve device");
  };
};
