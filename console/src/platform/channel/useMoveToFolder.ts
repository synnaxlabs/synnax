// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DisconnectedError,
  group,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { Impact } from "@/platform/impact";

/** @returns the folder, then each folder above it, nearest first. */
const retrieveChain = async (
  client: Client,
  key: group.Key,
): Promise<group.Group[]> => {
  await Promise.all([
    client.groups.retrieve(key),
    client.groups.retrieve({ ancestorsOf: [key] }),
  ]);
  return client.groups.getCachedChain(key).groups;
};

/**
 * @returns a function that moves channels into a folder, or out of every folder with
 * none given. It shows the records that the move changes first, and leaves out the
 * channels that the folder already holds.
 */
export const useMoveToFolder = (): ((
  channels: readonly channel.Channel[],
  folder?: group.Key,
) => void) => {
  const client = Synnax.use();
  const move = Impact.useMove();
  const handleError = Status.useErrorHandler();
  return (channels, folder) => {
    const moved = channels.filter((ch) => (ch.group ?? undefined) !== folder);
    if (moved.length === 0) return;
    const what =
      moved.length === 1 ? channel.displayName(moved[0]) : `${moved.length} channels`;
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const chain = folder == null ? [] : await retrieveChain(client, folder);
      await move({
        items: moved.map((ch) => ({
          id: channel.resourceID(ch.key),
          name: channel.displayName(ch),
        })),
        into: chain.map((g) => ({ id: group.resourceID(g.key), name: g.name })),
      });
    }, `Failed to move ${what}`);
  };
};
