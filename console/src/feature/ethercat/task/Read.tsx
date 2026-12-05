// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type ethercat, query } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Channel } from "@synnaxlabs/pluto";
import { deep, unique } from "@synnaxlabs/x";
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
  ReadChannelDetails,
  ReadDetailsTitle,
} from "@/feature/ethercat/task/ChannelDetails";
import { ChannelUsage } from "@/feature/ethercat/task/ChannelUsage";
import { slavesZ } from "@/feature/ethercat/task/checks";
import {
  bindOrphanedChannels,
  checkOrCreateIndex,
  fillStartupParameters,
  retrieveByName,
  retrieveSlaves,
} from "@/feature/ethercat/task/configure";
import { createSlaveReadChannel } from "@/feature/ethercat/task/create";
import { PortLabel } from "@/feature/ethercat/task/PortLabel";
import {
  bindReadChannel,
  createReadChannel,
  type DataTypes,
  deployedReadChannelName,
  deployReadConfigZ,
  entryAt,
  type EntryReadChannel,
  hasEntry,
  mappedChannels,
  READ_SCHEMAS,
  readBaseNames,
  type ReadChannel,
  readChannelName,
  readChannelOf,
  readDataType,
  readNameSuffix,
  type ReadSchemas,
} from "@/feature/ethercat/task/types";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const Properties = () => (
  <Flex.Box x grow wrap>
    <Task.Fields.SampleRate />
    <Task.Fields.StreamRate />
  </Flex.Box>
);

const toDataTypes = (channels: channel.Channel[]): DataTypes =>
  new Map(channels.map((c) => [c.key, c.dataType.toString()]));

const readChannelKeys = (slaves: ethercat.slave.Slave[]): number[] =>
  unique.unique(slaves.flatMap((s) => s.readBindings.map(({ channel }) => channel)));

/**
 * @returns the data types of the read channels that the slaves map, or undefined while
 * they load.
 */
const useDataTypes = (slaves: ethercat.slave.Slave[]): DataTypes | undefined => {
  const keys = readChannelKeys(slaves);
  const { data } = Channel.useResultMultiple(
    keys.length === 0 ? null : query.keysRequest(keys),
  );
  if (keys.length === 0) return new Map();
  return data == null ? undefined : toDataTypes(data);
};

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const { data: slave } = useRetrieve(ch.device == null ? null : { key: ch.device });
  const dataTypes = useDataTypes(slave == null ? [] : [slave]);
  const named =
    slave != null &&
    Device.isConfigured(slave) &&
    dataTypes != null &&
    hasEntry(ch) &&
    entryAt(slave.pdos.inputs, ch) != null;
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      nameDirection="y"
      port={<PortLabel ch={ch} entries={slave?.pdos.inputs ?? []} />}
      path={entry}
      channel={ch.channel}
      defaultName={named ? readChannelName(slave, ch, dataTypes) : undefined}
      suffix={named ? readNameSuffix(slave, ch, dataTypes) : undefined}
      skipped={ch.disabled}
      warned={!ch.disabled && slave != null && Device.needsSetup(slave)}
      portMaxChars={20}
    />
  );
};

const channelDetails = Component.renderProp(ReadChannelDetails);

const detailsTitle = Component.renderProp(ReadDetailsTitle);

const listItem = Component.renderProp(ChannelListItem);

const ContextMenuItems = (props: Task.ContextMenuItemProps<ReadChannel>) => (
  <>
    <AddSlaveEntriesItem
      {...props}
      path={path.config.channels}
      pdoType="inputs"
      createChannel={createSlaveReadChannel}
    />
    {Task.readChannelContextMenuItem(props)}
  </>
);

const contextMenuItems = Component.renderProp(ContextMenuItems);

const Form: FC = () => {
  const slaveResult = useRetrieveByKeys(
    Task.useChannelDeviceKeys(path.config.channels),
  );
  const slaves = slaveResult.data;
  const onRack = useRetrieveOnRack(slaves?.[0]?.rack).data;
  PForm.useCheck(path.config, slavesZ("inputs", slaves ?? [], onRack ?? []));
  const dataTypes = useDataTypes(slaves ?? []);
  const resolve = (ch: ReadChannel) => {
    const slave = slaves?.find(({ key }) => key === ch.device);
    if (slave == null || dataTypes == null || !hasEntry(ch)) return null;
    return { channel: readChannelOf(slave, ch, dataTypes) };
  };
  return (
    <Flex.Box y grow empty>
      <Task.Views.ListAndDetails<ReadChannel>
        path={path.config.channels}
        listItem={listItem}
        details={channelDetails}
        detailsTitle={detailsTitle}
        createChannel={createReadChannel}
        contextMenuItems={contextMenuItems}
        resolve={resolve}
        tareable
      />
      <ChannelUsage
        indexOptions={READ_INDEX_OPTIONS}
        pdoType="inputs"
        path={path.config.channels}
        slaves={slaves}
        slavesFailed={slaveResult.variant === "error"}
      />
    </Flex.Box>
  );
};

const READ_INDEX_OPTIONS = {
  indexProperty: "readIndex" as const,
  bindingsProperty: "readBindings" as const,
  nameSuffix: "_time" as const,
};

/** @throws when two new channels of the task share a name. */
const checkNamesUnique = (names: string[]): void => {
  const repeated = names.find((name, i) => names.indexOf(name) !== i);
  if (repeated != null)
    throw new Error(
      `Two channels of the task use the name ${repeated}. Choose another name for ` +
        "one of them.",
    );
};

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  const { slaves, rack, channelsBySlaveKey } = await retrieveSlaves<ReadChannel>(
    client,
    "inputs",
    config,
  );

  // The checks run before any create, so their failure leaves nothing behind.
  config.startupParameters = fillStartupParameters(
    slaves,
    config.channels,
    config.startupParameters,
  );
  const dataTypes = toDataTypes(
    await client.channels.retrieve(readChannelKeys(slaves)),
  );
  const plans = slaves.map((slave) => {
    const channels = channelsBySlaveKey.get(slave.key) ?? [];
    const missing = channels.filter((ch) => readChannelOf(slave, ch, dataTypes) === 0);
    return { slave, channels, missing };
  });
  const byName = await retrieveByName(
    client,
    unique.unique(
      plans.flatMap(({ slave, channels }) => readBaseNames(slave, channels, dataTypes)),
    ),
  );
  const bound = new Set(
    byName.size === 0
      ? []
      : (await client.ethercat.slaves.retrieve({})).flatMap(mappedChannels),
  );
  const nameOf = (slave: ethercat.slave.Slave, ch: EntryReadChannel) =>
    deployedReadChannelName(slave, ch, dataTypes, byName, bound);
  checkNamesUnique(
    plans.flatMap(({ slave, missing }) => missing.map((ch) => nameOf(slave, ch))),
  );

  for (const plan of plans) {
    const { slave, channels } = plan;
    const before = deep.copy(slave);
    const { index, changed } = await checkOrCreateIndex(
      client,
      slave,
      READ_INDEX_OPTIONS,
    );
    let modified = changed;
    // A new index clears the read channels of the slave, so every channel is missing.
    const missing = modified ? channels : plan.missing;
    if (missing.length > 0) modified = true;
    const toCreate = await bindOrphanedChannels({
      client,
      channels: missing,
      names: missing.map((ch) => nameOf(slave, ch)),
      index: () => index,
      mapped: mappedChannels(slave),
      bind: (ch, key) => bindReadChannel(slave, ch, key, dataTypes),
      getDataType: readDataType,
    });

    if (toCreate.length > 0) {
      const created = await client.channels.create(
        toCreate.map((ch) => ({
          name: nameOf(slave, ch),
          dataType: readDataType(ch),
          index,
        })),
      );

      created.forEach((c, i) => bindReadChannel(slave, toCreate[i], c.key, dataTypes));
    }

    if (modified)
      await client.ethercat.slaves.dispatch(
        slave.key,
        diff(before, slave, ["readIndex", "readBindings"]),
      );

    channels.forEach((ch) => {
      ch.channel = readChannelOf(slave, ch, dataTypes);
    });
  }

  return [config, rack];
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "ethercat_read",
  onConfigure,
});
