// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel as clientChannel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Access } from "@synnaxlabs/pluto";

import type { ContextMenuItemProps } from "@/platform/task/ChannelList";
import { getChannelNameID } from "@/platform/task/getChannelNameID";
import type { Channel, WriteChannelType } from "@/platform/task/types";

export interface WriteChannelContextMenuItemsProps extends ContextMenuItemProps<Channel> {}

const WriteChannelContextMenuItems: React.FC<WriteChannelContextMenuItemsProps> = ({
  channels,
  keys,
  target,
}) => {
  const key = keys[0];
  const canRename = Access.useUpdateGranted(clientChannel.TYPE_RESOURCE_ID);
  const channel = channels.find((ch) => ch.key === key);
  if (keys.length !== 1 || channel == null || !canRename) return null;
  const handleRename = (type: WriteChannelType) =>
    Text.edit(getChannelNameID(key, type), target);
  return (
    <>
      <Menu.Item itemKey="renameCmd" onClick={() => handleRename("cmd")}>
        <Icon.Rename />
        Rename command channel
      </Menu.Item>
      <Menu.Item itemKey="renameState" onClick={() => handleRename("state")}>
        <Icon.Rename />
        Rename state channel
      </Menu.Item>
      <Menu.Divider />
    </>
  );
};

export const writeChannelContextMenuItems = Component.renderProp(
  WriteChannelContextMenuItems,
);
