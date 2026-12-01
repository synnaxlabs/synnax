// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device, type query } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Device } from "@synnaxlabs/pluto";
import { useRef } from "react";

import { HARDWARE } from "@/feature/device/integrations";

const modelName = ({ make, model }: device.Device): string =>
  HARDWARE.find((h) => h.make === make)?.modelNames?.[model] ?? model;

/**
 * Notifies once for each unconfigured device that arrives on the change stream and is
 * new to the cache, such as a device that the Driver finds. A device written while the
 * stream is down arrives through a fetch and gives no notice.
 */
export const useListenForChanges = () => {
  const addStatus = Status.useAdder();
  const alreadyNotified = useRef<Set<device.Key>>(new Set());
  const handleSet = (dev: device.Device, origin: query.SetOrigin, added: boolean) => {
    if (
      origin !== "stream" ||
      !added ||
      dev.configured ||
      alreadyNotified.current.has(dev.key)
    )
      return;
    alreadyNotified.current.add(dev.key);
    addStatus<ReturnType<typeof device.deviceZ>>({
      variant: "info",
      name: dev.name,
      message: `${modelName(dev)} connected`,
      details: dev,
    });
  };
  Device.useSetSynchronizer(handleSet);
};

export const getKeyFromStatus = ({
  details,
}: {
  details?: unknown;
}): device.Key | null => {
  const parsed = device.deviceZ().safeParse(details);
  if (!parsed.success || parsed.data.configured) return null;
  return parsed.data.key;
};
