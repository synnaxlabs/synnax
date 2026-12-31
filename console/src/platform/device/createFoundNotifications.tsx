// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax as Client } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import type { destructor } from "@synnaxlabs/x";
import { useEffect, useRef } from "react";
import * as z from "zod";

import type { Adapter } from "@/platform/device/adapter";
import { useConfigureModal } from "@/platform/device/Configure";
import type { Found, Hardware } from "@/platform/device/integration";
import { findReplaceable } from "@/platform/device/replace";
import { useReportReplaced } from "@/platform/device/ReplaceMenuItem";
import type { Notifications } from "@/platform/notifications";

/** The fields of a device that a notice about it reads. */
export interface Arrival extends Pick<Found, "key" | "name" | "model" | "configured"> {}

export interface CreateFoundNotificationsArgs {
  hardware: Hardware;
  adapter: Adapter;
  /** The field of the status details that holds the key of the device. */
  detailsKey: string;
  /** Says that a device of the model is connected, such as "LabJack T7 connected". */
  message: (model: string) => string;
  /** Calls the handler with each device that the change stream adds to the cache. */
  onAdded: (
    client: Client,
    handler: (device: Arrival) => void,
  ) => destructor.Destructor;
}

export interface FoundNotifications {
  /**
   * Notifies once in a session for each unconfigured device that arrives on the change
   * stream, or that can take the place of a disconnected one.
   */
  useListenForChanges: () => void;
  /**
   * Shows a notice about an unconfigured device. It offers to replace each device whose
   * place the new one can take, and to configure the new one.
   */
  Notification: Notifications.Notification;
}

/** Creates the notices about the devices that the scans of an integration find. */
export const createFoundNotifications = ({
  hardware,
  adapter: { useFound, useReplace, replaceNote },
  detailsKey,
  message,
  onAdded,
}: CreateFoundNotificationsArgs): FoundNotifications => {
  const detailsZ = z.object({ [detailsKey]: z.string() });

  const useListenForChanges = (): void => {
    const client = Synnax.use();
    const found = useFound();
    const addStatus = Status.useAdder();
    const notified = useRef(new Set<string>());
    const notify = ({ key, name, model, configured }: Arrival): void => {
      if (configured || notified.current.has(key)) return;
      notified.current.add(key);
      addStatus<typeof detailsZ>({
        variant: "info",
        name,
        message: message(model),
        details: { [detailsKey]: key },
      });
    };
    useEffect(
      () => (client == null ? undefined : onAdded(client, notify)),
      [client, notify],
    );
    useEffect(() => {
      if (found == null) return;
      for (const d of found) if (findReplaceable(d, found).length > 0) notify(d);
    }, [found, notify]);
  };

  const Notification: Notifications.Notification = ({ status, silence }) => {
    const configure = useConfigureModal();
    const report = useReportReplaced();
    const found = useFound();
    const { update, variant } = useReplace({
      afterSuccess: ({ data }) => {
        silence(status.key);
        report(found?.find((d) => d.key === data.key)?.name ?? "", data);
      },
    });
    const deviceKey = detailsZ.parse(status.details)[detailsKey];
    const device = found?.find((d) => d.key === deviceKey);
    const old = found == null || device == null ? [] : findReplaceable(device, found);
    const busy = variant === "loading";
    // A replace from the menu, or a delete, can take the device away first.
    const gone = found != null && device == null;
    const question =
      old.length === 1
        ? `Does it replace ${old[0].name}?`
        : "Does it replace one of your devices?";
    const shown =
      old.length === 0
        ? status
        : {
            ...status,
            description: replaceNote == null ? question : `${question} ${replaceNote}`,
          };
    return (
      <Status.Notification
        status={shown}
        silence={silence}
        icon={hardware.icon}
        actions={
          gone ? undefined : (
            <>
              {old.map((o) => (
                <Button.Button
                  key={o.key}
                  variant="outlined"
                  size="tiny"
                  status={busy ? "loading" : undefined}
                  onClick={() => update({ key: o.key, replacement: deviceKey })}
                >
                  <Icon.Sync />
                  Replace {o.name}
                </Button.Button>
              ))}
              <Button.Button
                variant="outlined"
                size="tiny"
                disabled={busy}
                onClick={() => configure({ deviceKey, hardware })}
              >
                <Icon.Hardware />
                Configure
              </Button.Button>
            </>
          )
        }
      />
    );
  };
  Notification.match = (status) => detailsZ.safeParse(status.details).success;

  return { useListenForChanges, Notification };
};
