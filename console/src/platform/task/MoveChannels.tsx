// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DisconnectedError, type group } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { Channel as PChannel, Synnax } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { formPath } from "@/platform/task/types";

export interface MoveChannelsProps {
  /** The channels to move. A key of 0 stands for a channel that deploying creates. */
  channels: channel.Key[];
  /** Puts the name of each new channel in the picked folder. */
  onRename: (inFolder: (name: string) => string) => void;
}

/**
 * A submenu that moves channels of a task to a folder. A channel that exists moves, and
 * then the name of a new channel takes the folder.
 */
export const MoveChannels = ({
  channels,
  onRename,
}: MoveChannelsProps): ReactElement => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const home = Form.useFieldValue(formPath.project, { optional: true }) ?? undefined;
  const keys = channels.filter((key) => key !== 0);
  const hasNew = keys.length < channels.length;
  const { data: existing = [] } = PChannel.useResultMultiple(
    keys.length === 0 ? null : { where: { key: { in: keys } } },
  );
  const move = Channel.useMoveToFolder();
  const handleMove = (folder?: group.Key): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const chain = folder == null ? [] : await Channel.retrieveChain(client, folder);
      const prefix = chain.reduce(
        (below, { handle }) => `${handle}${Channel.SEPARATOR}${below}`,
        "",
      );
      move(await client.channels.retrieve(keys), folder, () => {
        if (hasNew) onRename((name) => prefix + Channel.splitPath(name).name);
      });
    }, "Failed to move channels");
  const [first] = existing;
  const isShared =
    existing.length === channels.length &&
    existing.every((ch) => ch.group === first.group);
  return (
    <Channel.FolderMenu
      current={isShared ? (first.group ?? null) : undefined}
      home={home}
      // The name of a new channel cannot reach a folder of another project.
      inProject={hasNew}
      onMove={handleMove}
    />
  );
};
