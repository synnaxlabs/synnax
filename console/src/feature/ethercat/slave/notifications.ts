// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, NotFoundError } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { useEffect, useRef } from "react";
import * as z from "zod";

import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { Device } from "@/platform/device";
import type { Notifications } from "@/platform/notifications";

const detailsZ = z.object({ unconfiguredEtherCATSlave: ethercat.slave.keyZ });

/**
 * Notifies once for each unconfigured typed EtherCAT slave that arrives on the change
 * stream and is new to the cache, such as a slave that the Driver finds.
 */
export const useListenForChanges = (): void => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const notified = useRef(new Set<ethercat.slave.Key>());
  useEffect(
    () =>
      client?.ethercat.slaves.onSet((slave, origin, added) => {
        if (
          origin !== "stream" ||
          !added ||
          slave.identifier !== "" ||
          notified.current.has(slave.key)
        )
          return;
        notified.current.add(slave.key);
        addStatus<typeof detailsZ>({
          variant: "info",
          name: slave.name,
          message: "EtherCAT slave connected",
          details: { unconfiguredEtherCATSlave: slave.key },
        });
      }),
    [client, addStatus],
  );
};

const Notification = Device.createConfigureNotification(
  detailsZ,
  (details) => details.unconfiguredEtherCATSlave,
  HARDWARE,
);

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
