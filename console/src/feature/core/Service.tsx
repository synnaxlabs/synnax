// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core/Service.css";

import { DisconnectedError, type Synnax as Client } from "@synnaxlabs/client";
import { installation } from "@synnaxlabs/client/installation/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Synnax } from "@synnaxlabs/pluto";
import { semver, TimeStamp, url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { retrieveInfo } from "@/feature/core/poll";
import { Update } from "@/feature/core/Update";
import { useConfirmRestart } from "@/feature/core/useConfirmRestart";
import { Connection } from "@/platform/connection";
import { Core } from "@/platform/core";
import { CoreLog } from "@/platform/core-log";
import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";
import { Runtime } from "@/platform/runtime";
import { SavedData } from "@/platform/saved-data";
import { Settings } from "@/platform/settings";
import { Version } from "@/platform/version";

const PHASES: Record<installation.Phase, string> = {
  starting: "Starting",
  running: "Running",
  stopping: "Stopping",
  stopped: "Stopped",
  failed: "Failed",
};

const retrieveLog = async (client: Client): Promise<CoreLog.Entry[]> =>
  (await client.installation.retrieveLog()).map(CoreLog.fromInstallation);

interface StateProps {
  state: installation.State;
}

const State = ({ state }: StateProps): ReactElement => {
  const { phase, started, diskFull } = state;
  const connection = Synnax.useConnectionStatus();
  if (!Core.useConnected())
    return (
      <Text.Text status={connection.variant}>{Connection.label(connection)}</Text.Text>
    );
  if (diskFull)
    return (
      <Text.Text status="error">
        {installation.describeDiskFull(state).message}
      </Text.Text>
    );
  return (
    <Flex.Box x align="center" gap="small">
      <Text.Text status={phase === "running" ? "success" : "loading"}>
        {PHASES[phase]}
      </Text.Text>
      {phase === "running" && (
        <Text.Text color={9}>
          for{" "}
          <Telem.Text.TimeSpanSince el="span" color={9} format="semantic">
            {started}
          </Telem.Text.TimeSpanSince>
        </Text.Text>
      )}
    </Flex.Box>
  );
};

interface AddressProps {
  children: string;
}

const Address = ({ children }: AddressProps): ReactElement => (
  <Flex.Box x align="center" gap="small">
    <Text.Text color={10} className={CSS.BE("core-settings", "value")}>
      {children}
    </Text.Text>
    <Button.Copy variant="text" size="small" text={children} tooltip="Copy address" />
  </Flex.Box>
);

const formatBackup = ({ time, version }: installation.Backup): string => {
  const made = `${time.toString("dateTime", "local")}, before the update`;
  // A Core before 0.61.0 recorded no version.
  if (!semver.versionZ.safeParse(version).success) return made;
  return `${made} from ${Version.format(version)}`;
};

const RestartEntry = (): ReactElement => {
  const client = Synnax.use();
  const connected = Core.useConnected();
  const scope = Core.useScope();
  const confirm = useConfirmRestart();
  const handleError = Status.useErrorHandler();
  const handleRestart = (): void =>
    handleError(
      async () => {
        if (client == null) throw new DisconnectedError();
        // The recordings can be other ones than those of the last read.
        const info = await client.installation.retrieve();
        const { activities, diskFull } = info?.state ?? {
          activities: [],
          diskFull: false,
        };
        if ((await confirm({ activities, diskFull, scope })) !== true) return;
        await client.installation.restart();
      },
      `Failed to restart ${scope?.name ?? "the Core"}`,
    );
  return (
    <Settings.Entry
      label="Restart"
      description="Recording stops while the Core restarts."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleRestart}>
        <Icon.Refresh />
        Restart
      </Button.Button>
    </Settings.Entry>
  );
};

interface FactsProps {
  info: installation.Info;
  /** Reads the info again. */
  refresh: () => void;
}

const Facts = ({ info, refresh }: FactsProps): ReactElement => {
  const { state, lastBackup } = info;
  // This Core keeps the backups of a linked one, so the list shows them there.
  const scope = Core.useScope();
  const diskFull = Core.useConnected() && state.diskFull;
  return (
    <Page.Card>
      <Settings.Entry
        label="Status"
        description={
          diskFull && (
            <Status.Description level="small" color={9}>
              {installation.describeDiskFull(state).detail}
            </Status.Description>
          )
        }
      >
        <State state={state} />
      </Settings.Entry>
      {state.addresses.length > 0 && (
        <Settings.Entry label="Address">
          <Flex.Box y gap="tiny">
            {state.addresses.map(({ host, networkHost, port }) => {
              const address = url.formatAddress(networkHost ?? host, port);
              return <Address key={address}>{address}</Address>;
            })}
          </Flex.Box>
        </Settings.Entry>
      )}
      <Settings.Entry label="Version">
        <Text.Text color={10} className={CSS.BE("core-settings", "value")}>
          {Version.format(state.version)}
        </Text.Text>
      </Settings.Entry>
      <Update info={info} refresh={refresh} />
      {state.disk != null && (
        <Settings.Entry label="Free disk">
          <Text.Text color={10}>
            {SavedData.nameSize(state.disk.free.valueOf())}
          </Text.Text>
        </Settings.Entry>
      )}
      {scope == null && (
        <Settings.Entry label="Last backup">
          <Text.Text color={lastBackup == null ? 9 : 10}>
            {lastBackup == null ? "None" : formatBackup(lastBackup)}
          </Text.Text>
        </Settings.Entry>
      )}
      <RestartEntry />
    </Page.Card>
  );
};

const SupportFileEntry = (): ReactElement => {
  const client = Synnax.use();
  const connected = Core.useConnected();
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  const handleSave = (): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await download({
        open: async () => await client.installation.retrieveSupportFile(),
        name: `synnax-support-${TimeStamp.now().toString("ISODate", "local")}`,
        extension: "zip",
      });
    }, "Failed to save the support file");
  return (
    <Settings.Entry
      label="Support file"
      description="Holds the log, the versions, and the settings of the Core. The secrets in the settings are removed, and nothing is sent."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleSave}>
        <Icon.Export />
        Save support file
      </Button.Button>
    </Settings.Entry>
  );
};

interface ReadFailureProps {
  message: string;
  error: Error | null;
}

const ReadFailure = ({ message, error }: ReadFailureProps): ReactElement | null =>
  error && (
    <Status.Summary
      level="small"
      variant="error"
      message={message}
      description={error.message}
    />
  );

const Log = ({ state }: StateProps): ReactElement => {
  const { data, error } = Core.usePoll(retrieveLog);
  const entries = data ?? [];
  const getCopyText = (): string =>
    [
      "Synnax Core log",
      `Version: ${state.version}`,
      `State: ${PHASES[state.phase]}`,
      `Copied: ${TimeStamp.now().toString("ISO", "UTC")}`,
      "",
      CoreLog.toText(entries),
    ].join("\n");
  return (
    <Flex.Box y gap="medium">
      <Flex.Box x align="center" justify="between">
        <Text.Text level="h5">Log</Text.Text>
        <Button.Copy variant="text" size="small" text={getCopyText}>
          Copy logs
        </Button.Copy>
      </Flex.Box>
      <ReadFailure message="Failed to read the log" error={error} />
      <CoreLog.View
        entries={entries}
        showDate
        className={CSS.BE("core-service", "log")}
      />
    </Flex.Box>
  );
};

const Content = (): ReactElement | null => {
  const { data: info, error, refresh } = Core.usePoll(retrieveInfo);
  const failure = (
    <ReadFailure message="Failed to read the state of the Core" error={error} />
  );
  if (info == null) return failure;
  return (
    <>
      {failure}
      <Facts info={info} refresh={refresh} />
      <Log state={info.state} />
      <Page.Card>
        <SupportFileEntry />
      </Page.Card>
    </>
  );
};

/**
 * The service that runs the Core, for its administrators: its state, its log, a support
 * file, an update, and a restart. Shows nothing for a Core that does not run as a
 * service, or to a user who may not see it.
 */
export const Service = (): ReactElement | null =>
  // The Core refuses each read of a user without this grant.
  Access.useUpdateGranted(installation.RESOURCE_ID) ? <Content /> : null;
