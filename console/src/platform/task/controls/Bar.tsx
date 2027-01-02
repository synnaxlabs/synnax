// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import type { Flex } from "@synnaxlabs/lyra/flex";
import { type ReactElement, type ReactNode, useState } from "react";

import { Actions } from "@/platform/task/controls/Actions";
import { Frame } from "@/platform/task/controls/Frame";
import { RedeployButton } from "@/platform/task/controls/RedeployButton";
import { StartStopButton } from "@/platform/task/controls/StartStopButton";
import { Status } from "@/platform/task/controls/Status";

export interface BarProps extends Flex.BoxProps {
  /** Absent for a task with no status. */
  status?: status.Status;
  running: boolean;
  /** Shows the redeploy button when the deployed config is stale. */
  drifted?: boolean;
  /** Names the start action "Deploy and start", for changes that a start deploys. */
  startDeploys?: boolean;
  /** Replaces the redeploy button's tooltip, to say what is stale. */
  redeployTooltip?: ReactNode;
  /** Hides the action row entirely, for a caller that cannot command the task. */
  hideActions?: boolean;
  /** Disables the deploy and start/stop actions, and is their tooltip. */
  disabledReason?: string;
  /** Shown when the status message is empty. */
  fallbackMessage?: string;
  /** Status variant of the start/stop button. A loading one leaves an enabled Stop. */
  startStopVariant?: status.Variant;
  /** Rendered inside the action row, before the deploy controls. */
  extraActions?: ReactNode;
  /** The task's settings, first in the action row. They show when the actions hide. */
  settings?: ReactNode;
  /** Unused when the actions hide. */
  onDeploy?: () => void;
  /** Redeploys a running task. Defaults to onDeploy. */
  onRedeploy?: () => void;
  onStop?: () => void;
}

// Says why Redeploy is disabled on a task that loads.
const loadingReason = (stat?: status.Status): string =>
  stat?.variant === "loading" && stat.message !== "" ? stat.message : "Task is loading";

/**
 * Presentational task controls bar: an expandable status next to the task settings, the
 * redeploy action, and the start/stop action.
 */
export const Bar = ({
  status: stat,
  running,
  drifted = false,
  startDeploys = false,
  redeployTooltip,
  hideActions = false,
  disabledReason,
  fallbackMessage,
  startStopVariant,
  extraActions,
  settings,
  onDeploy,
  onRedeploy = onDeploy,
  onStop,
  ...props
}: BarProps): ReactElement => {
  const [expanded, setExpanded] = useState(false);
  const handleToggle = () => setExpanded((prev) => !prev);
  const handleContract = () => setExpanded(false);
  // The button stays a working Stop while a start or stop loads.
  const loading = startStopVariant === "loading";
  const stoppable = running || loading;
  const handleStartStop = () => (stoppable ? onStop?.() : onDeploy?.());
  const disabled = disabledReason != null;
  return (
    <Frame expanded={expanded} onContract={handleContract} {...props}>
      <Status
        status={stat}
        expanded={expanded}
        onToggle={handleToggle}
        fallbackMessage={fallbackMessage}
      />
      {(!hideActions || settings != null) && (
        <Actions>
          {settings}
          {!hideActions && (
            <>
              {extraActions}
              <RedeployButton
                visible={drifted}
                tooltip={
                  disabledReason ?? (loading ? loadingReason(stat) : redeployTooltip)
                }
                onClick={() => onRedeploy?.()}
                disabled={disabled || loading}
              />
              <StartStopButton
                running={stoppable}
                deploys={startDeploys}
                onClick={handleStartStop}
                disabled={disabled}
                tooltip={disabledReason}
                statusVariant={loading ? undefined : startStopVariant}
              />
            </>
          )}
        </Actions>
      )}
    </Frame>
  );
};
