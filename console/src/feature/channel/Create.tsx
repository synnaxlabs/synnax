// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Access, Channel as PChannel } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Channel } from "@/platform/channel";
import { Empty } from "@/platform/empty";
import type { Group } from "@/platform/group";

/** The menu items that create a channel, in the group when one is given. */
export const CreateItems = ({
  group,
}: Partial<Group.CreateItemsProps>): ReactElement | null => {
  const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const create = Channel.useCreateModal();
  const createCalculated = Channel.useCalculatedModal();
  if (!granted) return null;
  return (
    <>
      <Menu.Item itemKey="createChannel" onClick={() => create({ group })}>
        <PChannel.CreateIcon />
        Create channel
      </Menu.Item>
      <Menu.Item
        itemKey="createCalculatedChannel"
        onClick={() => createCalculated({ group })}
      >
        <PChannel.CreateCalculatedIcon />
        Create calculated channel
      </Menu.Item>
    </>
  );
};

/** The empty state of a list of channels. It offers to create one. */
export const NoChannels = (): ReactElement => {
  const granted = Access.useCreateGranted(channel.TYPE_RESOURCE_ID);
  const create = Channel.useCreateModal();
  return (
    <Empty.Action
      message="No channels"
      action={granted ? "Create channel" : undefined}
      onClick={() => create()}
    />
  );
};
