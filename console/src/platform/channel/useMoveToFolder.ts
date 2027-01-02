// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DisconnectedError, group } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { retrieveChain } from "@/platform/channel/folders";
import { Impact } from "@/platform/impact";

/**
 * @returns a function that moves channels into a folder, or out of every folder with
 * none given. It shows the records that the move changes first, and leaves out the
 * channels that the folder already holds. It calls onMoved once the folder holds them
 * all, and never when the user cancels or the move fails.
 */
export const useMoveToFolder = (): ((
  channels: readonly channel.Channel[],
  folder?: group.Key,
  onMoved?: () => void,
) => void) => {
  const client = Synnax.use();
  const move = Impact.useMove();
  const handleError = Status.useErrorHandler();
  return (channels, folder, onMoved) => {
    const moved = channels.filter((ch) => (ch.group ?? undefined) !== folder);
    if (moved.length === 0) {
      onMoved?.();
      return;
    }
    const what =
      moved.length === 1 ? channel.displayName(moved[0]) : `${moved.length} channels`;
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const chain = folder == null ? [] : await retrieveChain(client, folder);
      const isMoved = await move({
        items: moved.map((ch) => ({
          id: channel.resourceID(ch.key),
          name: channel.displayName(ch),
        })),
        into: chain.map((g) => ({ id: group.resourceID(g.key), name: g.name })),
      });
      if (isMoved) onMoved?.();
    }, `Failed to move ${what}`);
  };
};
