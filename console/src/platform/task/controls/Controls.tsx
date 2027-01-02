// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import type { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { deep } from "@synnaxlabs/x";
import type { ReactNode } from "react";

import { Connection } from "@/platform/connection";
import { Framer } from "@/platform/framer";
import { Rack } from "@/platform/rack";
import { Bar } from "@/platform/task/controls/Bar";
import { Setting } from "@/platform/task/controls/Setting";
import { type DeployFailure, isFailureCurrent } from "@/platform/task/deploys";
import { useRegistry } from "@/platform/task/registry";
import { formPath } from "@/platform/task/types";
import { useDrifted, useUndeployed } from "@/platform/task/useDrifted";
import { useIsPreview } from "@/platform/task/useIsPreview";
import { useKey } from "@/platform/task/useKey";
import { useIsRunning, useStatus } from "@/platform/task/useStatus";

const path = deep.path<{
  config: { dataSavingDisabled: boolean; autoStart: boolean };
}>();

// The task-wide settings of the form, for a config that carries them.
const Settings = () => {
  const isPreview = useIsPreview();
  const dataSaving = Form.useField(path.config.dataSavingDisabled, {
    optional: true,
  });
  const autoStart = Form.useField(path.config.autoStart, { optional: true });
  return (
    <>
      {dataSaving != null && (
        <Setting
          label="Data saving"
          onIcon={<Icon.Database />}
          offIcon={<Icon.DatabaseOff />}
          value={!dataSaving.value}
          onChange={(v) => dataSaving.onChange(!v)}
          disabled={isPreview}
        />
      )}
      {autoStart != null && (
        <Setting
          label="Auto start"
          onIcon={<Icon.AutoStart />}
          offIcon={<Icon.AutoStartOff />}
          value={autoStart.value}
          onChange={autoStart.onChange}
          disabled={isPreview}
        />
      )}
    </>
  );
};

export interface ControlsProps extends Flex.BoxProps {
  /** Whether a deploy runs and has not sent its start command yet. */
  configuring?: boolean;
  /**
   * Shown in place of the task status until the Core sends a new task status, or until
   * the config differs from the one that the deploy tried.
   */
  failure?: DeployFailure;
  /** The tooltip of Redeploy. Defaults to a text that says the config changed. */
  redeployTooltip?: ReactNode;
  /** Runs the deploy pipeline: configure, save the row, issue start. */
  onDeploy: () => void;
  /** Issues a stop command to the live instance. */
  onStop: () => void;
}

/** Task controls bar wired to the surrounding task Form context. */
export const Controls = ({
  configuring = false,
  failure,
  redeployTooltip,
  onDeploy,
  onStop,
  ...props
}: ControlsProps) => {
  const taskStatus = useStatus();
  const knownStatus = Connection.useKnownStatus(taskStatus);
  const configHash = Form.useFieldValue(formPath.configHash);
  const running = useIsRunning();
  const key = useKey();
  const drifted = useDrifted();
  const undeployed = useUndeployed();
  const canControl = Framer.useCanCommand();
  const type = Form.useFieldValue(formPath.type);
  const rackKey = Form.useFieldValue(formPath.rack, { optional: true }) ?? null;
  const integration = useRegistry().getIntegration(type);
  const args =
    integration == null
      ? null
      : { integration: integration.prefix, name: integration.name };
  // A deploy moves the task to the rack of its device, so only a block on every rack
  // disables Start.
  const blocked = Rack.useBlockedReason(args && { ...args, rack: null });
  const warning = Rack.useBlockedReason(args && { ...args, rack: rackKey });

  const handleDeploy = () => {
    if (key == null) return;
    onDeploy();
  };
  const handleStop = () => {
    if (key == null) return;
    onStop();
  };

  let shownStatus = knownStatus;
  // The start command goes out only after the config saves, which can take seconds. A
  // loading status tells more, such as that the start waits for the Driver.
  if (configuring && knownStatus?.variant !== "loading")
    shownStatus = status.create({
      name: taskStatus?.name ?? "",
      variant: "loading",
      message: "Configuring task",
    });
  else if (
    failure != null &&
    isFailureCurrent(failure, { status: taskStatus, configHash })
  )
    shownStatus = failure.status;
  else if (knownStatus !== taskStatus) shownStatus = knownStatus;
  else if (warning != null && !running)
    shownStatus = status.create({
      name: taskStatus?.name ?? "",
      variant: "warning",
      ...warning,
    });
  let disabledReason: string | undefined;
  if (!running)
    if (configuring) disabledReason = "Configuring task";
    else if (blocked != null)
      disabledReason = [blocked.message, blocked.description]
        .filter((part) => part != null)
        .join(". ");
  let startStopVariant = status.keepVariants(taskStatus?.variant, "loading");
  // On a running task, a loading variant disables Redeploy and keeps Stop enabled.
  if (configuring) startStopVariant = running ? "loading" : undefined;

  return (
    <Bar
      status={shownStatus}
      running={running}
      drifted={drifted}
      startDeploys={undeployed}
      redeployTooltip={redeployTooltip}
      hideActions={!canControl}
      disabledReason={disabledReason}
      startStopVariant={startStopVariant}
      settings={<Settings />}
      onDeploy={handleDeploy}
      onStop={handleStop}
      {...props}
    />
  );
};
