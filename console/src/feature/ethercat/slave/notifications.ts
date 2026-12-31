// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError } from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { isConfigured, SLAVE_MODEL } from "@/feature/ethercat/device/types";
import { ADAPTER } from "@/feature/ethercat/slave/hardware";
import { Device } from "@/platform/device";
import type { Notifications } from "@/platform/notifications";

const { useListenForChanges, Notification } = Device.createFoundNotifications({
  hardware: HARDWARE,
  adapter: ADAPTER,
  detailsKey: "unconfiguredEtherCATSlave",
  message: () => "EtherCAT slave connected",
  onAdded: (client, handler) =>
    client.ethercat.slaves.onSet((s, origin, added) => {
      if (origin !== "stream" || !added) return;
      const { key, name } = s;
      handler({ key, name, model: SLAVE_MODEL, configured: isConfigured(s) });
    }),
});

export { useListenForChanges };

export const NOTIFICATIONS: Notifications.Notification[] = [Notification];

/** The notification rule for typed EtherCAT slave statuses. A slave is in use when it
 * has an identifier. */
export const NOTIFICATION_RULE: Notifications.Rule = {
  kind: () => "state",
  inUse: async ({ client, key }) => {
    try {
      return (await client.ethercat.slaves.retrieve({ key })).identifier !== "";
    } catch (e) {
      if (NotFoundError.matches(e)) return false;
      throw errors.fromUnknown(e);
    }
  },
  warningsDelayed: true,
};
