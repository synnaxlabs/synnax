// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core/Service.css";

import { DisconnectedError, type installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Installation, Synnax } from "@synnaxlabs/pluto";
import { errors, TimeSpan, TimeStamp, url } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { useConfirmRestart } from "@/feature/core/useConfirmRestart";
import { Connection } from "@/platform/connection";
import { CoreLog } from "@/platform/core-log";
import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";
import { Runtime } from "@/platform/runtime";
import { Settings as PlatformSettings } from "@/platform/settings";
import { Version } from "@/platform/version";

const REFRESH_INTERVAL = TimeSpan.seconds(5);

const PHASES: Record<installation.Phase, string> = {
  starting: "Starting",
  running: "Running",
  stopping: "Stopping",
  stopped: "Stopped",
  failed: "Failed",
};

const useConnected = (): boolean => {
  const { variant } = Synnax.useConnectionStatus();
  return variant === "success" || variant === "warning";
};

const toEntry = (entry: installation.LogEntry): CoreLog.Entry => {
  const { level, time, logger, message, error, fields } = entry;
  const parts = [message, error == null ? undefined : `error=${error}`, fields];
  return { level, time, logger, text: parts.filter((part) => part != null).join(" ") };
};

interface LogResult {
  entries: CoreLog.Entry[];
  error: Error | null;
}

/** Reads the log of the Core again and again while the Console is connected. */
const useLog = (): LogResult => {
  const client = Synnax.use();
  const connected = useConnected();
  const [result, setResult] = useState<LogResult>({ entries: [], error: null });
  useEffect(() => {
    if (client == null || !connected) return;
    let stopped = false;
    const refresh = async (): Promise<void> => {
      try {
        const log = await client.installation.retrieveLog();
        if (!stopped) setResult({ entries: log.map(toEntry), error: null });
      } catch (e) {
        if (stopped) return;
        const error = errors.fromUnknown(e);
        setResult((prev) => ({ ...prev, error }));
      }
    };
    void refresh();
    const interval = setInterval(() => void refresh(), REFRESH_INTERVAL.milliseconds);
    return () => {
      stopped = true;
      clearInterval(interval);
    };
  }, [client, connected]);
  return result;
};

/** Reads the state of the Core again and again while the Console is connected. */
const useInfo = (): installation.Info | null => {
  const { data } = Installation.useResult({});
  const refresh = Installation.useRefresh();
  const connected = useConnected();
  useEffect(() => {
    if (!connected) return;
    refresh({});
    const interval = setInterval(() => refresh({}), REFRESH_INTERVAL.milliseconds);
    return () => clearInterval(interval);
  }, [connected, refresh]);
  return data ?? null;
};

interface StateProps {
  state: installation.State;
}

const State = ({ state: { phase, started } }: StateProps): ReactElement => {
  const connection = Synnax.useConnectionStatus();
  if (!useConnected())
    return (
      <Text.Text status={connection.variant}>{Connection.label(connection)}</Text.Text>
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

const formatBackup = ({ time, version }: installation.Backup): string =>
  `${time.toString("dateTime", "local")}, before the update from ${Version.format(version)}`;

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
      const activities = info == null ? [] : info.state.activities;
      if ((await confirm({ activities })) !== true) return;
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
}

const Facts = ({ info }: FactsProps): ReactElement => {
  const { state, lastBackup, freeSpace } = info;
  return (
    <Page.Card>
      <PlatformSettings.Entry label="Status">
        <State state={state} />
      </PlatformSettings.Entry>
      {state.addresses.length > 0 && (
        <PlatformSettings.Entry label="Address">
          <Flex.Box y gap="tiny">
            {state.addresses.map(({ host, port }) => {
              const address = url.formatAddress(host, port);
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
      <PlatformSettings.Entry label="Last backup">
        <Text.Text color={lastBackup == null ? 9 : 10}>
          {lastBackup == null ? "None" : formatBackup(lastBackup)}
        </Text.Text>
      </PlatformSettings.Entry>
      {freeSpace != null && (
        <PlatformSettings.Entry label="Free disk space">
          <Text.Text color={10}>{freeSpace.gigabytes.toFixed(1)} GB</Text.Text>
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
        stream: await client.installation.retrieveSupportFile(),
        name: `synnax-support-${TimeStamp.now().toString("ISODate", "local")}`,
        extension: "zip",
      });
    }, "Failed to save the support file");
  return (
    <PlatformSettings.Entry
      label="Support file"
      description="Holds the log, the versions, and the settings of the Core, with each secret removed. Nothing is sent."
    >
      <Button.Button variant="outlined" disabled={!connected} onClick={handleSave}>
        <Icon.Export />
        Save support file
      </Button.Button>
    </PlatformSettings.Entry>
  );
};

const Log = ({ state }: StateProps): ReactElement => {
  const { entries, error } = useLog();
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
      {error != null && (
        <Status.Summary
          level="small"
          variant="error"
          message="Failed to read the log"
          description={error.message}
        />
      )}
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
 * file, and a restart. Shows nothing for a Core that does not run as a service.
 */
export const Service = (): ReactElement | null => {
  const info = useInfo();
  if (info == null) return null;
  return (
    <>
      <Facts info={info} />
      <Log state={info.state} />
      <Page.Card>
        <SupportFileEntry />
      </Page.Card>
    </>
  );
};
