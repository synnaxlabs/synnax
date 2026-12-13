// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import type { z } from "zod";

import { useConfigureModal } from "@/platform/device/Configure";
import type { Hardware } from "@/platform/device/integration";
import type { Notifications } from "@/platform/notifications";

/**
 * Creates the notification of a status that names an unconfigured device. Its button
 * opens the configure form of the device.
 * @param detailsZ - Matches the details of the status.
 * @param deviceKeyOf - Returns the key of the device from the details.
 */
export const createConfigureNotification = <Z extends z.ZodType>(
  detailsZ: Z,
  deviceKeyOf: (details: z.infer<Z>) => string,
  hardware: Hardware,
): Notifications.Notification => {
  const Notification: Notifications.Notification = ({ status, silence }) => {
    const configure = useConfigureModal();
    const deviceKey = deviceKeyOf(detailsZ.parse(status.details));
    return (
      <Status.Notification
        status={status}
        silence={silence}
        icon={hardware.icon}
        actions={
          <Button.Button
            variant="outlined"
            size="tiny"
            onClick={() => configure({ deviceKey, hardware })}
          >
            <Icon.Hardware />
            Configure
          </Button.Button>
        }
      />
    );
  };
  Notification.match = (status) => detailsZ.safeParse(status.details).success;
  return Notification;
};
