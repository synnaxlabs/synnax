// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, NotFoundError } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Access } from "@synnaxlabs/pluto";
import { deep, errors, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/opcua/device";
import { type ChannelKeyAndIDGetter, createForm } from "@/feature/opcua/task/Form";
import {
  deployWriteConfigZ,
  WRITE_SCHEMAS,
  type WriteChannel,
  type WriteSchemas,
} from "@/feature/opcua/task/types";
import { ContextMenu } from "@/platform/context-menu";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => <Device.Select />;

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

const getChannelKeyAndID: ChannelKeyAndIDGetter<WriteChannel> = ({
  cmdChannel,
  key,
}) => ({
  key: cmdChannel,
  id: Task.getChannelNameID(key, "cmd"),
});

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

const resolve = (bindings: Device.Bindings, ch: WriteChannel) => ({
  cmdChannel: Device.commandChannel(bindings, ch),
});

const TaskForm: FC = createForm<WriteChannel>({
  path: path.config.channels,
  convertNodeToChannel,
  getChannelKeyAndID,
  contextMenuItems,
  resolve,
});

const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const target = await Device.retrieveTarget(client, config.device);
  const before = deep.copy(target.bindings);
  const createdKeys: channel.Key[] = [];
  try {
    const commandsToCreate: WriteChannel[] = [];
    for (const channel of config.channels) {
      const key = Device.commandChannel(target.bindings, channel);
      if (!key) {
        commandsToCreate.push(channel);
        continue;
      }
      try {
        await client.channels.retrieve(key);
      } catch (e) {
        if (NotFoundError.matches(e)) commandsToCreate.push(channel);
        else throw errors.fromUnknown(e);
      }
    }
    if (commandsToCreate.length > 0) {
      const commandIndexes = await client.channels.create(
        commandsToCreate.map(({ name, nodeName }) => ({
          name: primitive.isNonZero(name)
            ? `${name}_time`
            : `${channel.escapeInvalidName(nodeName)}_cmd_time`,
          dataType: "timestamp",
          isIndex: true,
        })),
      );
      createdKeys.push(...commandIndexes.map(({ key }) => key));
      const commands = await client.channels.create(
        commandsToCreate.map(({ dataType, name, nodeName }, i) => ({
          name: primitive.isNonZero(name)
            ? name
            : `${channel.escapeInvalidName(nodeName)}_cmd`,
          dataType,
          index: commandIndexes[i].key,
        })),
      );
      createdKeys.push(...commands.map(({ key }) => key));
      commands.forEach(({ key }, i) =>
        Device.bindCommand(target.bindings, commandsToCreate[i], key),
      );
    }
    config.channels = config.channels.map((c) => ({
      ...c,
      cmdChannel: Device.commandChannel(target.bindings, c),
    }));
    await Device.writeBindings(client, target.key, before, target.bindings);
  } catch (e) {
    // Left in place, the new channels would take their names from a retry.
    if (createdKeys.length > 0)
      await client.channels.delete(createdKeys).catch(console.error);
    throw errors.fromUnknown(e);
  }
  return [config, target.rack];
};

export const Write = Task.wrapForm({
  Properties,
  Form: TaskForm,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "opc_write",
  onConfigure,
});
