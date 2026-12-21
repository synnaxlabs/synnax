// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, ethercat } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, errors, primitive } from "@synnaxlabs/x";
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
  checkIndexNameFree,
  findChannelsToCreate,
  indexName,
  retrieveByName,
  retrieveIndex,
  retrieveOrphanIndex,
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
  getEntryChannelName,
  hasEntry,
  mappedChannels,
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
    const { identifier, pdos } = slave;
    const cmdIndexName = (ch: EntryWriteChannel) =>
      primitive.isNonZero(ch.cmdChannelName)
        ? `${ch.cmdChannelName}_cmd_time`
        : `${getEntryChannelName(identifier, pdos.outputs, ch)}_cmd_time`;
    const cmdIndexNames = cmdMissing.map(cmdIndexName);
    const orphanCmdIndexes = await retrieveByName(client, cmdIndexNames);
    const cmdToCreate = await bindOrphanedChannels({
      client,
      slave: slave.key,
      channels: cmdMissing,
      names: cmdMissing.map((ch) => writeChannelNames(slave, ch).cmd),
      // A custom name can be a live channel of another device. A default name holds
      // the slave identifier, so only it is safe to reuse.
      index: (i) =>
        primitive.isZero(cmdMissing[i].cmdChannelName)
          ? orphanCmdIndexes.get(cmdIndexNames[i])?.key
          : undefined,
      mapped: mappedChannels(slave),
      bind: (ch, key) => bindWriteChannel(slave, ch, "command", key),
    });
    const stateNames = stateMissing.map((ch) => writeChannelNames(slave, ch).state);
    let stateIndex = 0;
    if (stateMissing.length > 0) {
      stateIndex = await retrieveIndex(client, slave, "outputs");
      if (stateIndex === 0) {
        // A custom name can be a live channel of another device.
        const defaults = stateMissing.filter((ch) =>
          primitive.isZero(ch.stateChannelName),
        );
        stateIndex = await retrieveOrphanIndex(
          client,
          slave,
          defaults.map((ch) => writeChannelNames(slave, ch).state),
        );
      }
    }
    const stateToCreate = await bindOrphanedChannels({
      client,
      channels: stateMissing,
      names: stateNames,
      index: () => stateIndex,
      mapped: mappedChannels(slave),
      bind: (ch, key) => bindWriteChannel(slave, ch, "state", key),
    });
    const createStateNames = stateToCreate.map(
      (ch) => writeChannelNames(slave, ch).state,
    );
    if (createStateNames.length > 0 && stateIndex === 0)
      checkIndexNameFree(slave, "outputs", createStateNames);

    await Task.withSharedIndex(
      client,
      {
        found: stateIndex,
        name: indexName(slave, "outputs"),
        names: createStateNames,
      },
      async (index) => {
        // The state index comes first: a name that a channel holds stops the deploy
        // before it writes any channel.
        const shared = stateToCreate.length > 0 ? await index() : 0;
        const createdKeys: channel.Key[] = [];
        try {
          if (cmdToCreate.length > 0) {
            const cmdIndexes = await client.channels.create(
              cmdToCreate.map((ch) => ({
                name: cmdIndexName(ch),
                dataType: "timestamp",
                isIndex: true,
              })),
            );
            createdKeys.push(...cmdIndexes.map(({ key }) => key));
            const cmdChannels = await client.channels.create(
              cmdToCreate.map((ch, i) => ({
                name: writeChannelNames(slave, ch).cmd,
                dataType: entryDataType(ch),
                index: cmdIndexes[i].key,
              })),
            );
            createdKeys.push(...cmdChannels.map(({ key }) => key));
            cmdToCreate.forEach((ch, i) =>
              bindWriteChannel(slave, ch, "command", cmdChannels[i].key),
            );
          }
          if (stateToCreate.length > 0) {
            const stateChannels = await client.channels.create(
              stateToCreate.map((ch, i) => ({
                name: createStateNames[i],
                dataType: entryDataType(ch),
                index: shared,
              })),
            );
            createdKeys.push(...stateChannels.map(({ key }) => key));
            stateToCreate.forEach((ch, i) =>
              bindWriteChannel(slave, ch, "state", stateChannels[i].key),
            );
          }
          await client.ethercat.slaves.dispatch(
            slave.key,
            diff(before, slave, ["writeBindings"]),
          );
        } catch (e) {
          // Left in place, the new channels would take their names from a retry.
          if (createdKeys.length > 0)
            await client.channels.delete(createdKeys).catch(console.error);
          throw errors.fromUnknown(e);
        }
      },
    );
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
