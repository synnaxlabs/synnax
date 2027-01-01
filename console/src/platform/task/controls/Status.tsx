// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status as PStatus } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";

export interface ExpandableStatusProps extends Omit<Flex.BoxProps, "children"> {
  /** The status to display. Absent for a task with no status. */
  status?: status.Status;
  /** Whether the status is expanded */
  expanded: boolean;
  /** Callback when expand/collapse is toggled */
  onToggle: () => void;
  /** Fallback message when status.message is empty */
  fallbackMessage?: string;
}

export const Status = ({
  status: stat,
  expanded,
  onToggle,
  fallbackMessage,
  className,
  ...props
}: ExpandableStatusProps): ReactElement => {
  if (stat == null)
    return (
      <Flex.Box
        x
        align="center"
        gap="small"
        className={CSS.cls(
          CSS.B("task-status"),
          CSS.BM("task-status", "absent"),
          className,
        )}
        {...props}
      >
        <PStatus.Indicator variant="disabled" />
        <Text.Text level="p" status="disabled" weight={500}>
          No status
        </Text.Text>
      </Flex.Box>
    );
  const hasDescription = Boolean(stat.description);
  const message = stat.message || fallbackMessage;
  const ExpansionIcon = expanded ? Icon.Collapse : Icon.Expand;

  const getCopyText = () => status.toString(stat);

  return (
    <Button.Button
      className={CSS.cls(CSS.B("task-status"), className)}
      el="div"
      variant="text"
      direction={expanded ? "y" : "x"}
      onClick={onToggle}
      tabIndex={0}
      {...props}
    >
      <Flex.Box
        x
        align="start"
        gap="small"
        justify="between"
        grow
        className={CSS.BE("task-status", "message")}
      >
        <Flex.Box
          x
          align="start"
          gap="small"
          className={CSS.BE("task-status", "message-content")}
        >
          <Text.Text level="p" className={CSS.BE("task-status", "indicator")}>
            <PStatus.Indicator variant={stat.variant} />
          </Text.Text>
          <Flex.Box y gap="tiny" className={CSS.BE("task-status", "message-body")}>
            <Text.Text
              level="p"
              status={stat.variant}
              weight={500}
              overflow="wrap"
              className={CSS.BE("task-status", "message-text")}
            >
              {message}
            </Text.Text>
            {!expanded && hasDescription && (
              <PStatus.Description
                level="small"
                color={9}
                overflow="wrap"
                lineClamp={2}
                className={CSS.BE("task-status", "summary")}
              >
                {stat.description}
              </PStatus.Description>
            )}
          </Flex.Box>
        </Flex.Box>
        {expanded && (
          <Flex.Box x>
            <Telem.Text.TimeStamp
              className={CSS.BE("task-status", "time-stamp")}
              level="tiny"
              color={9}
              format="time"
              displayTimeZone="local"
              variant="numeric"
            >
              {stat.time}
            </Telem.Text.TimeStamp>
            <Button.Copy
              className={CSS.BE("task-status", "copy-button")}
              text={getCopyText}
              variant="outlined"
              size="small"
              textColor={10}
            >
              Copy diagnostics
            </Button.Copy>
          </Flex.Box>
        )}
      </Flex.Box>
      <ExpansionIcon className={CSS.BE("task-status", "expand-indicator")} />
      {expanded && hasDescription && (
        <PStatus.Description
          level="p"
          color={9}
          className={CSS.BE("task-status", "description")}
        >
          {stat.description}
        </PStatus.Description>
      )}
    </Button.Button>
  );
};
