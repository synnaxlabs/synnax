// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

export interface StartStopButtonProps extends Omit<Button.ButtonProps, "onClick"> {
  /** Whether the task is currently running */
  running: boolean;
  /** Whether a start also deploys the task's changes. */
  deploys?: boolean;
  /** Click handler */
  onClick: () => void;
  /** Button status variant */
  statusVariant?: status.Variant;
}

export const StartStopButton = ({
  running,
  deploys = false,
  onClick,
  statusVariant,
  tooltip,
  ...props
}: StartStopButtonProps): ReactElement => {
  const name = running ? "Stop" : deploys ? "Deploy and start" : "Start";
  return (
    <Button.Button
      status={statusVariant ?? (running ? "error" : undefined)}
      // The first click turns Start into Stop, so a double click must not also stop.
      onClick={(e) => {
        if (e.detail <= 1) onClick();
      }}
      size="medium"
      variant="filled"
      aria-label={name}
      tooltip={tooltip ?? name}
      {...props}
    >
      {running ? <Icon.Stop /> : <Icon.Play />}
    </Button.Button>
  );
};
