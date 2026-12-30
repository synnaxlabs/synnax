// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type rack, type Synnax } from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import { ADAPTER, HARDWARE } from "@/feature/ni/device/hardware";
import { SCAN_TYPE } from "@/feature/ni/task/types";
import { Device } from "@/platform/device";
import type { Notifications } from "@/platform/notifications";

const { useListenForChanges, Notification } = Device.createFoundNotifications({
  hardware: HARDWARE,
  adapter: ADAPTER,
  detailsKey: "unconfiguredNIDevice",
  message: (model) => `${model} connected`,
  onAdded: (client, handler) =>
    client.ni.devices.onSet((d, origin, added) => {
      if (origin !== "stream" || !added) return;
      const { key, name } = d;
      handler({ key, name, model: d.model, configured: d.identifier != null });
    }),
});

export { useListenForChanges };

export const NOTIFICATIONS: Notifications.Notification[] = [Notification];

/** The notification rule for typed NI device statuses. A device is in use when it has
 * an identifier. */
export const NOTIFICATION_RULE: Notifications.Rule = {
  kind: () => "state",
  inUse: async ({ client, key }) => {
    try {
      return (await client.ni.devices.retrieve({ key })).identifier != null;
    } catch (e) {
      if (NotFoundError.matches(e)) return false;
      throw errors.fromUnknown(e);
    }
  },
  warningsDelayed: true,
};

/** The NI scanner for the task notification rule. It finds configured devices in the
 * typed device table. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Synnax, rack: rack.Key): Promise<boolean> =>
    (await client.ni.devices.retrieve({ where: { rack: { eq: rack } } })).some(
      ({ identifier }) => identifier != null,
    ),
};
