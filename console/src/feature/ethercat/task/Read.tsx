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
import { deep, errors, primitive, unique } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ethercat/device";
import {
  diff,
  useRetrieve,
  useRetrieveByKeys,
  useRetrieveMultiple,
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
  checkIndexNameFree,
  fillStartupParameters,
  indexName,
  retrieveByName,
  retrieveIndex,
  retrieveOrphanIndex,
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
  NO_TAKE_BACK,
  READ_SCHEMAS,
  readBaseNames,
  type ReadChannel,
  readChannelName,
  readChannelOf,
  readDataType,
  readNameSuffix,
  type ReadSchemas,
  type TakeBack,
  takenBackChannel,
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

/**
 * @returns the channels that a deploy of the channels can take back, or null while they
 * load.
 */
const useTakeBack = (
  slaves: ethercat.slave.Slave[],
  channels: ReadChannel[],
  dataTypes: DataTypes | undefined,
): TakeBack | null => {
  const names =
    dataTypes == null
      ? []
      : unique.unique(
          slaves.flatMap((slave) =>
            readBaseNames(
              slave,
              channels
                .filter((ch) => ch.device === slave.key)
                .filter(hasEntry)
                .filter((ch) => entryAt(slave.pdos.inputs, ch) != null),
              dataTypes,
            ),
          ),
        );
  const named = Channel.useResultMultiple(
    names.length === 0 ? null : { where: { name: { in: names } } },
  ).data;
  const all = useRetrieveMultiple(names.length === 0 ? null : {}).data;
  if (dataTypes == null) return null;
  if (names.length === 0) return NO_TAKE_BACK;
  if (named == null || all == null) return null;
  return {
    byName: new Map(named.map((c) => [c.name, c])),
    bound: new Set(all.flatMap(mappedChannels)),
  };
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
  const takeBack = useTakeBack(named ? [slave] : [], [ch], dataTypes);
  const taken =
    named && takeBack != null
      ? takenBackChannel(slave, ch, dataTypes, takeBack)
      : undefined;
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      nameDirection="y"
      port={<PortLabel ch={ch} entries={slave?.pdos.inputs ?? []} />}
      path={entry}
      // The slave does not bind a taken-back channel yet, so a rename writes the name
      // of the task channel.
      channel={taken == null ? ch.channel : 0}
      reused={taken != null}
      defaultName={
        named ? (taken?.name ?? readChannelName(slave, ch, dataTypes)) : undefined
      }
      suffix={named && taken == null ? readNameSuffix(slave, ch, dataTypes) : undefined}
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
  const channels = PForm.useFieldValue(path.config.channels);
  const takeBack = useTakeBack(slaves ?? [], channels, dataTypes);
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
        pdoType="inputs"
        path={path.config.channels}
        slaves={slaves}
        slavesFailed={slaveResult.variant === "error"}
        takeBack={takeBack}
      />
    </Flex.Box>
  );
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
  const takeBack: TakeBack = {
    byName,
    bound: new Set(
      byName.size === 0
        ? []
        : (await client.ethercat.slaves.retrieve({})).flatMap(mappedChannels),
    ),
  };
  const nameOf = (slave: ethercat.slave.Slave, ch: EntryReadChannel) =>
    deployedReadChannelName(slave, ch, dataTypes, takeBack);
  checkNamesUnique(
    plans.flatMap(({ slave, missing }) => missing.map((ch) => nameOf(slave, ch))),
  );

  // Binds a channel to each missing channel of the slave, creating those that no
  // orphaned channel holds.
  const bindMissing = async (
    slave: ethercat.slave.Slave,
    missing: EntryReadChannel[],
  ): Promise<void> => {
    const before = deep.copy(slave);
    const names = missing.map((ch) => nameOf(slave, ch));
    let index = await retrieveIndex(client, slave, "inputs");
    if (index === 0) {
      const defaults = missing.filter((ch) => primitive.isZero(ch.name));
      index = await retrieveOrphanIndex(
        client,
        slave,
        defaults.map((ch) => nameOf(slave, ch)),
      );
    }
    const toCreate = await bindOrphanedChannels({
      client,
      channels: missing,
      names,
      index: () => index,
      mapped: mappedChannels(slave),
      bind: (ch, key) => bindReadChannel(slave, ch, key, dataTypes),
      getDataType: readDataType,
    });
    if (toCreate.length > 0) {
      const createdIndex = index === 0;
      if (createdIndex) {
        checkIndexNameFree(
          slave,
          "inputs",
          toCreate.map((ch) => nameOf(slave, ch)),
        );
        index = await Task.createSharedIndex(client, indexName(slave, "inputs"));
      }
      let created: channel.Channel[];
      try {
        created = await client.channels.create(
          toCreate.map((ch) => ({
            name: nameOf(slave, ch),
            dataType: readDataType(ch),
            index,
          })),
        );
      } catch (e) {
        // Left in place, the new index would block each later deploy by its name.
        if (createdIndex) await client.channels.delete(index);
        throw errors.fromUnknown(e);
      }
      created.forEach((c, i) => bindReadChannel(slave, toCreate[i], c.key, dataTypes));
    }
    await client.ethercat.slaves.dispatch(
      slave.key,
      diff(before, slave, ["readBindings"]),
    );
  };

  for (const { slave, channels, missing } of plans) {
    if (missing.length > 0) await bindMissing(slave, missing);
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
