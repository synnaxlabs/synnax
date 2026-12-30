// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, query, task } from "@synnaxlabs/client";
import { Channel } from "@synnaxlabs/pluto";

import { useCommand } from "@/platform/task/useCommand";
import { useIsRunning } from "@/platform/task/useStatus";

const useChannelCommand = (
  type: string,
  failure: string,
): ((channels: channel.Key[]) => void) => {
  const send = useCommand<{ keys: channel.Key[] }>(type, failure, task.TARE_TIMEOUT);
  return (keys) => send({ keys });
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
