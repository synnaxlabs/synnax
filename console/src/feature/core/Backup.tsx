// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { core, DisconnectedError, link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { TimeStamp } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Core } from "@/platform/core";
import { CoreLink } from "@/platform/core-link";
import { Runtime } from "@/platform/runtime";
import { Settings } from "@/platform/settings";

/** Saves a backup of the Core. Shows nothing to a user who may not create one. */
export const Backup = (): ReactElement | null => {
  const client = Synnax.use();
  const granted = Access.useCreateGranted(core.BACKUP_RESOURCE_ID);
  const connected = Core.useConnected();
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
      description="Holds every record of the Core, but no telemetry. The file has password hashes and encrypted secrets in it, so keep it in a safe place. Keep a copy of the secrets.key file of this Core too. Without it, a restore clears the password of every user and the value of every stored secret."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleSave}>
        <Icon.Export />
        Save backup
      </Button.Button>
    </Settings.Entry>
  );
};

const OpenLinkedBackups = (): ReactElement | null => {
  const { data = [] } = CoreLink.useBackups();
  const open = CoreLink.useBackupsModal();
  if (data.length === 0) return null;
  return (
    <Settings.Entry
      label="Backups of other Cores"
      description="This Core keeps them over its links. They stay when a link is deleted."
    >
      <Button.Button variant="outlined" onClick={() => open()}>
        {CoreLink.showBackupsLabel(data.length)}
      </Button.Button>
    </Settings.Entry>
  );
};

/** Leads to the backups of linked Cores. Shows nothing while this Core has none. */
export const LinkedBackups = (): ReactElement | null =>
  Access.useRetrieveGranted(link.backup.RESOURCE_ID) ? <OpenLinkedBackups /> : null;
