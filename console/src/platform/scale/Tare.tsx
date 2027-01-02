// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type task, TimeSpan, TimeStamp } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import { format } from "@/platform/scale/format";
import { Task } from "@/platform/task";

/** @returns when a tare was taken: `at 09:14`, or `on Dec 26 at 09:14`. */
const timeText = (time: TimeStamp, now: TimeStamp): string => {
  const clock = `at ${Telem.Text.formatTime(time, TimeSpan.MINUTE)}`;
  // A form can hold a copy of the time that lost its class.
  if (new TimeStamp(time).isSameDay(now, "local")) return clock;
  return `on ${Telem.Text.formatDate(time, now)} ${clock}`;
};

export interface TareProps {
  channel: channel.Key;
  /** The tare of the channel. Absent while it has none. */
  tare?: task.Tare;
  /** The unit of the value, or empty when it is not sure. */
  unit: string;
  /** The task skips the channel, so it has no value to tare. */
  skipped: boolean;
}

/** Zeroes a channel at its present value, and shows the offset until it is cleared. */
export const Tare = ({
  channel,
  tare,
  unit,
  skipped,
}: TareProps): ReactElement | null => {
  const isPreview = Task.useIsPreview();
  const isRunning = Task.useIsRunning();
  const takeTare = Task.useTare();
  const clearTare = Task.useClearTare();
  const now = useNow(Telem.Text.nextMidnight);
  if (isPreview && tare == null) return null;
  let blocked: string | undefined;
  if (skipped) blocked = "Enable the channel to tare";
  else if (!isRunning) blocked = "Start the task to tare";
  return (
    <Input.Item label="Tare" padHelpText={false}>
      {!isPreview && (
        <Flex.Box
          x
          align="center"
          gap="small"
          className={CSS.BE("scale-section", "tare")}
        >
          <Button.Button
            variant="outlined"
            size="small"
            disabled={blocked != null}
            onClick={() => takeTare([channel])}
            tooltip={blocked}
          >
            <Icon.Tare />
            Tare
          </Button.Button>
          {tare != null && (
            <Button.Button
              variant="text"
              size="small"
              onClick={() => clearTare([channel])}
            >
              Clear
            </Button.Button>
          )}
        </Flex.Box>
      )}
      {tare != null && (
        <Text.Text level="small" color={9}>
          {format(tare.offset, unit)} reads as 0, tared {timeText(tare.time, now)}
        </Text.Text>
      )}
    </Input.Item>
  );
};
