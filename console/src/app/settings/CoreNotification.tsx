// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Status } from "@synnaxlabs/lyra/status";
import type { ReactElement } from "react";

import { SERVICE_SECTION, useOpen } from "@/app/settings/tab";
import { Notifications } from "@/platform/notifications";
import { Version } from "@/platform/version";
import { Session } from "@/session";

interface OpenCoreActionProps {
  label: string;
}

const OpenCoreAction = ({ label }: OpenCoreActionProps): ReactElement => {
  const open = useOpen(SERVICE_SECTION);
  return (
    <Button.Button variant="outlined" size="small" onClick={open}>
      {label}
    </Button.Button>
  );
};

/** Leads from the notices of a new Core with the key prefix to the Core page. */
const createNotification = (
  keyPrefix: string,
  label: string,
): Notifications.Notification => {
  const CoreNotification: Notifications.Notification = ({ status, silence }) => {
    // The page opens in a tab, and only a project holds tabs.
    const canOpen = Session.Project.useSelectIsAnySelected();
    return (
      <Status.Notification
        status={status}
        silence={silence}
        actions={canOpen ? <OpenCoreAction label={label} /> : undefined}
      />
    );
  };
  CoreNotification.match = Notifications.matchPrefix(keyPrefix);
  return CoreNotification;
};

export const NOTIFICATIONS: Notifications.Notification[] = [
  createNotification(Version.CORE_UPDATE_KEY_PREFIX, "Update"),
  createNotification(Version.CORE_REFUSED_KEY_PREFIX, "Open settings"),
];
