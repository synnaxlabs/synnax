// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ethercat } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ethercat/device";
import {
  diff,
  useRetrieve,
  useRetrieveByKeys,
  useRetrieveOnRack,
} from "@/feature/ethercat/slave/queries";
import { AddSlaveEntriesItem } from "@/feature/ethercat/task/AddSlaveEntriesItem";
import {
  WriteChannelDetails,
  WriteDetailsTitle,
} from "@/feature/ethercat/task/ChannelDetails";
import { ChannelUsage } from "@/feature/ethercat/task/ChannelUsage";
import { slavesZ } from "@/feature/ethercat/task/checks";
import {
  bindOrphanedChannels,
  findChannelsToCreate,
  retrieveSlaves,
} from "@/feature/ethercat/task/configure";
import { createSlaveWriteChannel } from "@/feature/ethercat/task/create";
import { PortLabel } from "@/feature/ethercat/task/PortLabel";
import {
  bindWriteChannel,
  createWriteChannel,
  deployWriteConfigZ,
  entryAt,
  entryDataType,
  type EntryWriteChannel,
  hasEntry,
  WRITE_SCHEMAS,
  type WriteChannel,
  writeChannelNames,
  writeChannelOf,
  type WriteSchemas,
} from "@/feature/ethercat/task/types";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => (
  <Flex.Box x grow wrap>
    <Task.Fields.ExecutionRate />
    <Task.Fields.StateUpdateRate />
  </Flex.Box>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  const names =
    slave != null &&
    Device.isConfigured(slave) &&
    hasEntry(ch) &&
    entryAt(slave.pdos.outputs, ch) != null
      ? writeChannelNames(slave, ch)
      : undefined;
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      port={<PortLabel ch={ch} entries={slave?.pdos.outputs ?? []} />}
      path={entry}
      channel={ch.cmdChannel}
      defaultName={names?.cmd}
      stateChannel={ch.stateChannel}
      stateDefaultName={names?.state}
      skipped={ch.disabled}
      warned={!ch.disabled && slave != null && Device.needsSetup(slave)}
      nameDirection="y"
      portMaxChars={20}
    />
  );
};

const channelDetails = Component.renderProp(WriteChannelDetails);

const detailsTitle = Component.renderProp(WriteDetailsTitle);

const listItem = Component.renderProp(ChannelListItem);

const ContextMenuItems = (props: Task.ContextMenuItemProps<WriteChannel>) => (
  <>
    <AddSlaveEntriesItem
      {...props}
      path={path.config.channels}
      pdoType="outputs"
      createChannel={createSlaveWriteChannel}
    />
    {Task.writeChannelContextMenuItems(props)}
  </>
);

const contextMenuItems = Component.renderProp(ContextMenuItems);

const Form: FC = () => {
  const slaveResult = useRetrieveByKeys(
    Task.useChannelDeviceKeys(path.config.channels),
  );
  const slaves = slaveResult.data;
  const onRack = useRetrieveOnRack(slaves?.[0]?.rack).data;
  PForm.useCheck(path.config, slavesZ("outputs", slaves ?? [], onRack ?? []));
  const resolve = (ch: WriteChannel) => {
    const slave = slaves?.find(({ key }) => key === ch.device);
    if (slave == null || !hasEntry(ch)) return null;
    return {
      cmdChannel: writeChannelOf(slave, ch, "command"),
      stateChannel: writeChannelOf(slave, ch, "state"),
    };
  };
  return (
    <Flex.Box y grow empty>
      <Task.Views.ListAndDetails<WriteChannel>
        path={path.config.channels}
        listItem={listItem}
        details={channelDetails}
        detailsTitle={detailsTitle}
        createChannel={createWriteChannel}
        contextMenuItems={contextMenuItems}
        resolve={resolve}
      />
      <ChannelUsage
        pdoType="outputs"
        path={path.config.channels}
        slaves={slaves}
        slavesFailed={slaveResult.variant === "error"}
      />
    </Flex.Box>
  );
};

/** Sets the command and state channels of each channel from the slave bindings. */
const setChannels = (
  slave: ethercat.slave.Slave,
  channels: EntryWriteChannel[],
): void =>
  channels.forEach((ch) => {
    ch.cmdChannel = writeChannelOf(slave, ch, "command");
    ch.stateChannel = writeChannelOf(slave, ch, "state");
  });

const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
) => {
  const { slaves, rack, channelsBySlaveKey } = await retrieveSlaves<WriteChannel>(
    client,
    "outputs",
    config,
  );

  for (const slave of slaves) {
    const channels = channelsBySlaveKey.get(slave.key) ?? [];
    const before = deep.copy(slave);
    // The command and state of a pair are checked apart: deleting one must recreate
    // only that one, leaving the other bound where the device already maps it.
    const cmdMissing = await findChannelsToCreate(client, channels, (ch) =>
      writeChannelOf(slave, ch, "command"),
    );
    const stateMissing = await findChannelsToCreate(client, channels, (ch) =>
      writeChannelOf(slave, ch, "state"),
    );
    if (cmdMissing.length === 0 && stateMissing.length === 0) {
      setChannels(slave, channels);
      continue;
    }
    const cmdToCreate = await bindOrphanedChannels({
      client,
      slave,
      channels: cmdMissing,
      names: cmdMissing.map((ch) => writeChannelNames(slave, ch).cmd),
      isNamed: ({ cmdChannelName }) => primitive.isNonZero(cmdChannelName),
      bind: (ch, key) => bindWriteChannel(slave, ch, "command", key),
    });
    const stateToCreate = await bindOrphanedChannels({
      client,
      slave,
      channels: stateMissing,
      names: stateMissing.map((ch) => writeChannelNames(slave, ch).state),
      isNamed: ({ stateChannelName }) => primitive.isNonZero(stateChannelName),
      bind: (ch, key) => bindWriteChannel(slave, ch, "state", key),
    });
    await Task.withNewChannels(client, async (create) => {
      const cmdChannels = await create(
        cmdToCreate.map((ch) => ({
          name: writeChannelNames(slave, ch).cmd,
          dataType: entryDataType(ch),
        })),
      );
      cmdToCreate.forEach((ch, i) =>
        bindWriteChannel(slave, ch, "command", cmdChannels[i].key),
      );
      const stateChannels = await create(
        stateToCreate.map((ch) => ({
          name: writeChannelNames(slave, ch).state,
          dataType: entryDataType(ch),
        })),
      );
      stateToCreate.forEach((ch, i) =>
        bindWriteChannel(slave, ch, "state", stateChannels[i].key),
      );
      await client.ethercat.slaves.dispatch(
        slave.key,
        diff(before, slave, ["writeBindings"]),
      );
    });
    setChannels(slave, channels);
  }

  return [config, rack];
};

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "ethercat_write",
  onConfigure,
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
