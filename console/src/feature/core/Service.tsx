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
import { Synnax } from "@synnaxlabs/pluto";
import { semver, TimeStamp, url } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { retrieveInfo, useConnected, usePoll } from "@/feature/core/poll";
import { Update } from "@/feature/core/Update";
import { useConfirmRestart } from "@/feature/core/useConfirmRestart";
import { Connection } from "@/platform/connection";
import { CoreLog } from "@/platform/core-log";
import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";
import { Runtime } from "@/platform/runtime";
import { Settings as PlatformSettings } from "@/platform/settings";
import { Version } from "@/platform/version";

const PHASES: Record<installation.Phase, string> = {
  starting: "Starting",
  running: "Running",
  stopping: "Stopping",
  stopped: "Stopped",
  failed: "Failed",
};

const toEntry = (entry: installation.LogEntry): CoreLog.Entry => {
  const { level, time, logger, message, error, fields } = entry;
  const parts = [message, error == null ? undefined : `error=${error}`, fields];
  return { level, time, logger, text: parts.filter((part) => part != null).join(" ") };
};

const retrieveLog = async (client: Client): Promise<CoreLog.Entry[]> =>
  (await client.installation.retrieveLog()).map(toEntry);

interface StateProps {
  state: installation.State;
}

const State = ({ state }: StateProps): ReactElement => {
  const { phase, started, diskFull } = state;
  const connection = Synnax.useConnectionStatus();
  if (!useConnected())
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
  const connected = useConnected();
  const confirm = useConfirmRestart();
  const handleError = Status.useErrorHandler();
  const handleRestart = (): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      // The recordings can be other ones than those of the last read.
      const info = await client.installation.retrieve();
      const { activities, diskFull } = info?.state ?? {
        activities: [],
        diskFull: false,
      };
      if ((await confirm({ activities, diskFull })) !== true) return;
      await client.installation.restart();
    }, "Failed to restart the Core");
  return (
    <PlatformSettings.Entry
      label="Restart"
      description="Recording stops while the Core restarts."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleRestart}>
        <Icon.Refresh />
        Restart
      </Button.Button>
    </PlatformSettings.Entry>
  );
};

interface FactsProps {
  info: installation.Info;
  /** Reads the info again. */
  refresh: () => void;
}

const Facts = ({ info, refresh }: FactsProps): ReactElement => {
  const { state, lastBackup, freeSpace } = info;
  const diskFull = useConnected() && state.diskFull;
  return (
    <Page.Card>
      <PlatformSettings.Entry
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
      </PlatformSettings.Entry>
      {state.addresses.length > 0 && (
        <PlatformSettings.Entry label="Address">
          <Flex.Box y gap="tiny">
            {state.addresses.map(({ host, networkHost, port }) => {
              const address = url.formatAddress(networkHost ?? host, port);
              return <Address key={address}>{address}</Address>;
            })}
          </Flex.Box>
        </PlatformSettings.Entry>
      )}
      <PlatformSettings.Entry label="Version">
        <Text.Text color={10} className={CSS.BE("core-settings", "value")}>
          {Version.format(state.version)}
        </Text.Text>
      </PlatformSettings.Entry>
      <Update info={info} refresh={refresh} />
      <PlatformSettings.Entry label="Last backup">
        <Text.Text color={lastBackup == null ? 9 : 10}>
          {lastBackup == null ? "None" : formatBackup(lastBackup)}
        </Text.Text>
      </PlatformSettings.Entry>
      {freeSpace != null && (
        <PlatformSettings.Entry label="Free disk space">
          <Text.Text
            color={diskFull ? undefined : 10}
            status={diskFull ? "error" : undefined}
          >
            {freeSpace.gigabytes.toFixed(1)} GB
          </Text.Text>
        </PlatformSettings.Entry>
      )}
      <RestartEntry />
    </Page.Card>
  );
};

const SupportFileEntry = (): ReactElement => {
  const client = Synnax.use();
  const connected = useConnected();
  const download = Runtime.useDownload();
  const handleError = Status.useErrorHandler();
  const handleSave = (): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      await download({
        stream: async () => await client.installation.retrieveSupportFile(),
        name: `synnax-support-${TimeStamp.now().toString("ISODate", "local")}`,
        extension: "zip",
      });
    }, "Failed to save the support file");
  return (
    <PlatformSettings.Entry
      label="Support file"
      description="Holds the log, the versions, and the settings of the Core. The secrets in the settings are removed, and nothing is sent."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleSave}>
        <Icon.Export />
        Save support file
      </Button.Button>
    </PlatformSettings.Entry>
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
  const { data, error } = usePoll(retrieveLog);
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

/**
 * The service that runs the Core, for its administrators: its state, its log, a support
 * file, an update, and a restart. Shows nothing for a Core that does not run as a
 * service.
 */
export const Service = (): ReactElement | null => {
  const { data: info, error, refresh } = usePoll(retrieveInfo);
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
