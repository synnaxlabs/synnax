// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, query, TimeSpan } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel, Synnax } from "@synnaxlabs/pluto";
import * as z from "zod";

import { useKey } from "@/platform/task/useKey";
import { useIsRunning } from "@/platform/task/useStatus";

// The Driver answers within 140 seconds: two minutes for the values of a tare, then 20
// seconds for the Core to store it. A longer wait here means that its answer shows.
const TIMEOUT = TimeSpan.seconds(150);

/**
 * @returns a function that sends the task a command on its channels, and shows the
 * error when the Driver refuses it or does not answer.
 */
const useChannelCommand = (
  type: string,
  failure: string,
): ((channels: channel.Key[]) => void) => {
  const client = Synnax.use();
  const key = useKey();
  const addStatus = Status.useAdder();
  const handleError = Status.useErrorHandler();
  return (keys) => {
    if (client == null) throw new DisconnectedError();
    if (key == null) throw new Error("Task has not been configured");
    handleError(async () => {
      const { variant, name, message, description } =
        await client.tasks.executeCommandSync({
          task: key,
          type,
          args: { keys },
          timeout: TIMEOUT,
          statusDataZ: z.unknown(),
        });
      if (variant === "error") addStatus({ variant, name, message, description });
    }, failure);
  };
};

/** @returns a function that zeroes the task's channels at their present values. */
export const useTare = (): ((channels: channel.Key[]) => void) =>
  useChannelCommand("tare", "Failed to tare");

/** @returns a function that removes the tares of the task's channels. */
export const useClearTare = (): ((channels: channel.Key[]) => void) =>
  useChannelCommand("clear_tare", "Failed to clear the tare");

export interface Tareable {
  /** The float channels among the given ones. */
  floats: channel.Key[];
  /** The task runs, so a tare applies now. */
  running: boolean;
}

/**
 * @returns the float channels among the given ones and whether the task runs. A key of
 * 0 stands for no channel.
 */
export const useTareable = (channels: channel.Key[]): Tareable => {
  const keys = channels.filter((key) => key !== 0);
  const { data } = Channel.useResultMultiple(
    keys.length === 0 ? null : query.keysRequest(keys),
  );
  const running = useIsRunning();
  const floats = (data ?? [])
    .filter(({ key, dataType }) => keys.includes(key) && dataType.isFloat)
    .map(({ key }) => key);
  return { floats, running };
};
