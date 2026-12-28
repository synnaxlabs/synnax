// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { core, DisconnectedError } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useConnected } from "@/feature/core/poll";
import { Runtime } from "@/platform/runtime";
import { Settings } from "@/platform/settings";

/** Saves a backup of the Core. Shows nothing to a user who may not create one. */
export const Backup = (): ReactElement | null => {
  const client = Synnax.use();
  const granted = Access.useCreateGranted(core.BACKUP_RESOURCE_ID);
  const connected = useConnected();
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  if (!granted) return null;
  const handleSave = (): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await download({
        open: async () => await client.core.retrieveBackup(),
        name: `synnax-backup-${TimeStamp.now().toString("ISODate", "local")}`,
        extension: "tar",
      });
    }, "Failed to save the backup");
  return (
    <Settings.Entry
      label="Backup"
      description="Holds every record of the Core, but no telemetry. The file has password hashes and encrypted secrets in it, so keep it in a safe place. To use it, a Core also needs the secrets.key file of this Core, which is not in it."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleSave}>
        <Icon.Export />
        Save backup
      </Button.Button>
    </Settings.Entry>
  );
};
