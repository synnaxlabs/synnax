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

const OpenCoreAction = (): ReactElement => {
  const open = useOpen(SERVICE_SECTION);
  return (
    <Button.Button variant="outlined" size="small" onClick={open}>
      Update
    </Button.Button>
  );
};

/** Leads from the notice of a new Core to the page that installs it. */
const CoreNotification: Notifications.Notification = ({ status, silence }) => (
  <Status.Notification
    status={status}
    silence={silence}
    actions={[<OpenCoreAction key="update" />]}
  />
);
CoreNotification.match = Notifications.matchPrefix(Version.CORE_UPDATE_KEY_PREFIX);

export const NOTIFICATIONS: Notifications.Notification[] = [CoreNotification];
