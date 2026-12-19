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
import { deep, type TimeStamp } from "@synnaxlabs/x";
import type { ReactNode } from "react";

import { Framer } from "@/platform/framer";
import { Rack } from "@/platform/rack";
import { Bar } from "@/platform/task/controls/Bar";
import { Setting } from "@/platform/task/controls/Setting";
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

/** A deploy that failed before the task took its start command. */
export interface DeployFailure {
  status: status.Status;
  /** The time of the task status when the deploy failed. Absent for no status. */
  taskStatusTime?: TimeStamp;
  /** The hash of the config that the deploy tried. */
  configHash: string;
}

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

  let shownStatus: status.Status | undefined = taskStatus;
  // The start command goes out only after the config saves, which can take seconds.
  if (configuring)
    shownStatus = status.create({
      name: taskStatus?.name ?? "",
      variant: "loading",
      message: "Configuring task",
    });
  else if (
    failure != null &&
    failure.taskStatusTime?.valueOf() === taskStatus?.time.valueOf() &&
    failure.configHash === configHash
  )
    shownStatus = failure.status;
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
      disabledReason =
        blocked.description == null
          ? blocked.message
          : `${blocked.message}. ${blocked.description}`;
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
