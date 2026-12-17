// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  labjack,
  NotFoundError,
  type rack,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { useEffect, useRef } from "react";
import * as z from "zod";

import { HARDWARE } from "@/feature/labjack/device/hardware";
import { SCAN_TYPE } from "@/feature/labjack/device/types";
import { Device } from "@/platform/device";
import type { Notifications } from "@/platform/notifications";

const detailsZ = z.object({ unconfiguredLabJackDevice: labjack.device.keyZ });

/**
 * Notifies once for each unconfigured typed LabJack device that arrives on the change
 * stream and is new to the cache, such as a device that the Driver finds. A device
 * written while the stream is down arrives through a fetch and gives no notice.
 */
export const useListenForChanges = (): void => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const notified = useRef(new Set<labjack.device.Key>());
  useEffect(
    () =>
      client?.labjack.devices.onSet((dev, origin, added) => {
        if (
          origin !== "stream" ||
          !added ||
          dev.identifier !== "" ||
          notified.current.has(dev.key)
        )
          return;
        notified.current.add(dev.key);
        addStatus<typeof detailsZ>({
          variant: "info",
          name: dev.name,
          message: `LabJack ${dev.model.toUpperCase()} connected`,
          details: { unconfiguredLabJackDevice: dev.key },
        });
      }),
    [client, addStatus],
  );
};

const Notification: Notifications.Notification = ({ status, silence }) => {
  const configure = Device.useConfigureModal();
  const { unconfiguredLabJackDevice: deviceKey } = detailsZ.parse(status.details);
  return (
    <Status.Notification
      status={status}
      silence={silence}
      icon={HARDWARE.icon}
      actions={
        <Button.Button
          variant="outlined"
          size="tiny"
          onClick={() => configure({ deviceKey, hardware: HARDWARE })}
        >
          <Icon.Hardware />
          Configure
        </Button.Button>
      }
    />
  );
};
Notification.match = (status) => detailsZ.safeParse(status.details).success;

export const NOTIFICATIONS: Notifications.Notification[] = [Notification];

/** The notification rule for typed LabJack device statuses. A device is in use when it
 * has an identifier. */
export const NOTIFICATION_RULE: Notifications.Rule = {
  kind: () => "state",
  inUse: async ({ client, key }) => {
    try {
      return (await client.labjack.devices.retrieve({ key })).identifier !== "";
    } catch (e) {
      if (NotFoundError.matches(e)) return false;
      throw errors.fromUnknown(e);
    }
  },
  warningsDelayed: true,
};

/** The LabJack scanner for the task notification rule. It finds configured devices in
 * the typed device table. */
export const SCANNER = {
  scanType: SCAN_TYPE,
  hasConfiguredDevice: async (client: Client, rack: rack.Key): Promise<boolean> =>
    (await client.labjack.devices.retrieve({ where: { rack: { eq: rack } } })).some(
      ({ identifier }) => identifier !== "",
    ),
};
