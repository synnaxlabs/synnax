// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/task/Task.css";

import { channel, type modbus } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { DataType, deep, id, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Server } from "@/feature/modbus/server";
import { AddressField } from "@/feature/modbus/task/AddressField";
import {
  bind,
  heldBy,
  readChannels,
  readLocation,
} from "@/feature/modbus/task/bindings";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenReadChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
import { PlannedNames, usePlannedName } from "@/feature/modbus/task/plannedNames";
import { RegisterField } from "@/feature/modbus/task/Register";
import {
  RegisterMap,
  RegisterMapProvider,
  useOverlaps,
} from "@/feature/modbus/task/RegisterMap";
import {
  deployReadConfigZ,
  isStringReadChannel,
  isVariableDensityReadChannel,
  READ_CHANNEL_SCHEMAS,
  READ_SCHEMAS,
  type ReadChannel,
  readChannelName,
  readDataType,
  type ReadSchemas,
  UNSUPPORTED_DATA_TYPES,
} from "@/feature/modbus/task/types";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const Properties = () => (
  <>
    <Server.Select />
    <Flex.Box x grow wrap>
      <Task.Fields.SampleRate />
      <Task.Fields.StreamRate />
    </Flex.Box>
  </>
);

const COLUMNS: List.Column[] = [
  { name: "Type", width: "30rem", field: true },
  { name: "Address", width: "24rem", field: true },
  { name: "Data type", width: "26rem", field: true },
  {
    name: "Byte order",
    width: "var(--console-modbus-byte-order-width, 27rem)",
    field: true,
  },
];

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const dev = Server.useFromConfig();
  const overlapping = useOverlaps(path.config.channels, itemKey);
  const planned = usePlannedName(ch.key);
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={
        planned ??
        (dev == null
          ? undefined
          : readChannelName(channel.escapeInvalidName(dev.name), ch))
      }
    >
      <List.Cell>
        <RegisterField path={entry} schemas={READ_CHANNEL_SCHEMAS} />
      </List.Cell>
      <List.Cell>
        <AddressField path={entry} variant="shadow" overlapping={overlapping} />
      </List.Cell>
      <List.Cell>
        <DataTypeCell
          path={entry}
          channel={ch}
          hideDataTypes={UNSUPPORTED_DATA_TYPES}
        />
      </List.Cell>
      <List.Cell>
        {isVariableDensityReadChannel(ch) && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={ch.dataType}
          />
        )}
        {isStringReadChannel(ch) && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={DataType.STRING.toString()}
          />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
};

const createMapChannel = (type: ReadChannel["type"], address: number): ReadChannel => ({
  ...READ_CHANNEL_SCHEMAS[type].parse({ type, address }),
  ...Task.READ_CHANNEL_OVERRIDE,
  key: id.create(),
});

const listItem = Component.renderProp(ChannelListItem);

const map = ({ selected, onSelect }: Task.Views.PortsProps<ReadChannel>) => (
  <RegisterMap
    path={path.config.channels}
    createChannel={createMapChannel}
    selected={selected}
    onSelect={onSelect}
  />
);

interface ReadPlan {
  /** The index of the reads, or 0 when the task has none yet. */
  index: channel.Key;
  /** The channel that each enabled read keeps, by key. */
  channels: Map<string, channel.Key>;
  /** The name of the channel that deploying creates for each other read, by key. */
  creates: Map<string, string>;
}

const indexName = (server: modbus.server.Server): string =>
  `${channel.escapeInvalidName(server.name)}_time`;

// The Driver skips a disabled channel, so it keeps its channel and binds no read. Its
// binding would replace the one of an enabled channel that reads the same value. A read
// takes back its own channel when the binding of its value is held, when that channel
// has the index and data type of the read, and no other channel holds it.
const planReads = (
  planner: Task.Planner,
  server: modbus.server.Server,
  channels: ReadChannel[],
): ReadPlan => {
  const safeName = channel.escapeInvalidName(server.name);
  const enabled = channels.filter((c) => !c.disabled);
  const held = heldBy(channels.filter((c) => c.disabled));
  const nameOf = (c: ReadChannel) =>
    primitive.isNonZero(c.name) ? c.name : readChannelName(safeName, c);
  // A task keeps the index of its own channels. A task with none takes the index of
  // the reads of the server, as the tasks of a legacy device shared its index.
  const name = indexName(server);
  const mapped = channels.map((c) => planner.retrieve(c.channel));
  const others = server.reads.map((b) => planner.retrieveVisible(b.channel));
  const ownIndex = Task.retrieveSharedIndex(planner, mapped, name);
  const index = primitive.isNonZero(ownIndex)
    ? ownIndex
    : Task.retrieveSharedIndex(planner, others, name);
  // Each index has its own read of a value, so a read keeps the channel on its index.
  // A virtual channel has no index, so a read keeps it only when it is its own.
  const bound = new Map(
    enabled.map((c) => [
      c.key,
      readChannels(server, c)
        .map((key) => planner.retrieveVisible(key))
        .find(
          (ch) =>
            ch != null &&
            (ch.virtual ? ch.key === c.channel : index !== 0 && ch.index === index),
        ) ?? null,
    ]),
  );
  const keys = new Map(enabled.map((c) => [c.key, bound.get(c.key)?.key ?? 0]));
  const own = new Map(enabled.map((c) => [c.key, planner.retrieve(c.channel)]));
  planner.readNames(enabled.filter((c) => !primitive.isNonZero(c.name)).map(nameOf));
  const plan: ReadPlan = { index, channels: new Map(), creates: new Map() };
  // Deploying takes the index that a failed deploy left only under the plain name.
  const left = index === 0 ? planner.leftIndex(name) : null;
  const createsOn = left?.name === name ? left.key : index;
  const keeps = (c: ReadChannel): channel.Channel | null => {
    if (!held(c, keys.get(c.key) ?? 0)) return bound.get(c.key) ?? null;
    if (index === 0) return null;
    const mine = own.get(c.key) ?? null;
    const dataType = readDataType(c) ?? DataType.UINT8.toString();
    if (mine == null || held(c, mine.key)) return null;
    return mine.index === index && mine.dataType.toString() === dataType ? mine : null;
  };
  for (const c of enabled) {
    const ch = keeps(c);
    if (ch != null) plan.channels.set(c.key, ch.key);
    else
      plan.creates.set(
        c.key,
        primitive.isNonZero(c.name)
          ? c.name
          : planner.claim(nameOf(c), {
              variant: "data",
              dataType: readDataType(c) ?? DataType.UINT8.toString(),
              index: createsOn,
            }),
      );
  }
  return plan;
};

const Form: FC = () => {
  const dev = Server.useFromConfig();
  const channels = PForm.useFieldValue(path.config.channels);
  const held = heldBy(channels);
  const resolve = (c: ReadChannel) => {
    if (dev == null || c.disabled) return null;
    // Another index can read the same value, so an entry keeps a channel bound to it.
    const reads = readChannels(dev, c);
    const bound = reads.includes(c.channel) ? c.channel : (reads.at(0) ?? 0);
    return held(c, bound) ? null : { channel: bound };
  };
  const [plan] = Task.useChannelPlans(
    [{ key: dev?.key, name: dev?.name, reads: dev?.reads, channels }],
    (planner) => (dev == null ? [] : [planReads(planner, dev, channels)]),
  );
  return (
    <PlannedNames value={plan?.creates ?? NO_NAMES}>
      <RegisterMapProvider>
        <Task.Views.List
          path={path.config.channels}
          createChannel={getOpenReadChannel}
          contextMenuItems={Task.readChannelContextMenuItem}
          tareable
          listItem={listItem}
          resolve={resolve}
          map={map}
          columns={COLUMNS}
          checkable
        />
      </RegisterMapProvider>
    </PlannedNames>
  );
};

const NO_NAMES: ReadonlyMap<string, string> = new Map();

const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.modbus.servers.retrieve({ key: config.device });
  const enabled = config.channels.filter((c) => !c.disabled);
  if (enabled.length === 0) return [config, server.rack];
  const plan = await Task.planChannels(client, (planner) =>
    planReads(planner, server, config.channels),
  );
  const bound = new Map(plan.channels);
  const toCreate = enabled.filter((c) => plan.creates.has(c.key));
  const names = toCreate.map((c) => plan.creates.get(c.key) ?? "");
  await Task.withSharedIndex(
    client,
    { found: plan.index, name: indexName(server), names },
    async (index) => {
      if (toCreate.length > 0) {
        const shared = await index();
        const channels = await Task.createChannels(
          client,
          toCreate.map((c, i) => ({
            name: names[i],
            dataType: readDataType(c) ?? DataType.UINT8.toString(),
            index: shared,
          })),
        );
        channels.forEach((key, i) => bound.set(toCreate[i].key, key));
      }
      enabled.forEach((c) => {
        c.channel = bound.get(c.key) ?? 0;
      });
      await bind(client, server, {
        reads: enabled.map((c) => ({ location: readLocation(c), channel: c.channel })),
      });
    },
  );
  return [config, server.rack];
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "modbus_read",
  onConfigure,
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
