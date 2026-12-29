// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Access } from "@synnaxlabs/pluto";
import { deep, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/opcua/device";
import {
  type ChannelGetter,
  type ChannelNamer,
  createForm,
} from "@/feature/opcua/task/Form";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  type WriteChannel,
  type WriteSchemas,
} from "@/feature/opcua/task/types";
import { ContextMenu } from "@/platform/context-menu";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => (
  <>
    <Device.Select />
    <Task.FolderField />
  </>
);

// A write goes to a whole node, so a member of a structure is not a write channel.
const convertNodeToChannel = (node: Device.ScannedNode): WriteChannel | null =>
  node.field !== ""
    ? null
    : {
        key: node.nodeId,
        nodeName: node.name,
        nodeId: node.nodeId,
        name: "",
        cmdChannel: 0,
        disabled: false,
        dataType: node.dataType,
      };

const getChannel: ChannelGetter<WriteChannel> = (entry, key) => ({
  path: entry.cmdChannel,
  label: "Command channel",
  id: Task.getChannelNameID(key, "cmd"),
});

const channelName: ChannelNamer = ({ name, nodeName }) => {
  if (primitive.isNonZero(name)) return name;
  return nodeName === "" ? undefined : `${channel.escapeInvalidName(nodeName)}_cmd`;
};

interface ContextMenuItemProps extends Task.ContextMenuItemProps<WriteChannel> {}

const ContextMenuItem: React.FC<ContextMenuItemProps> = ({
  channels,
  keys,
  target,
}) => {
  const canRename = Access.useUpdateGranted(channel.TYPE_RESOURCE_ID);
  if (keys.length !== 1 || !canRename) return null;
  const key = keys[0];
  const cmdChannel = channels.find((ch) => ch.key === key)?.cmdChannel;
  if (cmdChannel == null) return null;
  const handleRename = () => Text.edit(Task.getChannelNameID(key, "cmd"), target);
  return (
    <>
      <ContextMenu.RenameItem onClick={handleRename} />
      <Menu.Divider />
    </>
  );
};

const contextMenuItems = Component.renderProp(ContextMenuItem);

const TaskForm: FC = createForm<WriteChannel>({
  path: path.config.channels,
  convertNodeToChannel,
  getChannel,
  channelName,
  contextMenuItems,
});

export const Write = Task.wrapForm({
  Properties,
  Form: TaskForm,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "opc_write",
});
