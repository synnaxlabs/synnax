// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/task/Task.css";

import { channel, type modbus, PathError, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { DataType, deep, errors, id, primitive } from "@synnaxlabs/x";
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
import { ICD } from "@/platform/icd";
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

// A task keeps the index of its own channels. A task with none takes the index of the
// first read on the server that the caller can retrieve, as the tasks of a legacy
// device shared its index. A channel that is gone, or that has no index, gives none.
const indexOf = (
  planner: Task.Planner,
  { reads }: modbus.server.Server,
  channels: ReadChannel[],
): channel.Key => {
  const indexed = (ch: channel.Channel | null): boolean => ch != null && ch.index !== 0;
  const own = channels.map((c) => planner.retrieve(c.channel)).find(indexed);
  const other = reads.map((b) => planner.retrieveVisible(b.channel)).find(indexed);
  if (own != null) return planner.retrieve(own.index)?.key ?? 0;
  return planner.retrieveVisible(other?.index ?? 0)?.key ?? 0;
};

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
  const index = indexOf(planner, server, channels);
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
        primitive.isNonZero(c.name) ? c.name : planner.claim(nameOf(c)),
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

// Creates the index of the reads of a task whose channels have none. A channel that
// holds its name could be the index of another server, so the task does not take it.
const createIndex = async (
  client: Synnax,
  server: modbus.server.Server,
): Promise<channel.Key> => {
  const name = `${channel.escapeInvalidName(server.name)}_time`;
  try {
    const created = await client.channels.create({
      name,
      dataType: "timestamp",
      isIndex: true,
    });
    return created.key;
  } catch (e) {
    if (!PathError.matches(e)) throw errors.fromUnknown(e);
    const taken = await client.channels.retrieve({ name: [name] });
    if (taken.length === 0) throw errors.fromUnknown(e);
    throw new Error(
      `A channel named ${name} already exists. Rename or delete it, or give the ` +
        "task a channel that it indexes, then deploy again.",
      { cause: e },
    );
  }
};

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
  if (toCreate.length > 0) {
    let { index } = plan;
    const createdIndex = index === 0;
    if (createdIndex) index = await createIndex(client, server);
    let channels: channel.Channel[];
    try {
      channels = await client.channels.create(
        toCreate.map((c) => ({
          name: plan.creates.get(c.key) ?? "",
          dataType: readDataType(c) ?? DataType.UINT8.toString(),
          index,
        })),
      );
    } catch (e) {
      // Left in place, the new index would take its name from a retry.
      if (createdIndex) await client.channels.delete(index);
      throw errors.fromUnknown(e);
    }
    channels.forEach((ch, i) => bound.set(toCreate[i].key, ch.key));
  }
  enabled.forEach((c) => {
    c.channel = bound.get(c.key) ?? 0;
  });
  await bind(client, server, {
    reads: enabled.map((c) => ({ location: readLocation(c), channel: c.channel })),
  });
  return [config, server.rack];
};

const useRedeployTooltip = () => ICD.useRedeployTooltip([], { deploysDevice: true });

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "modbus_read",
  onConfigure,
  useRedeployTooltip,
});
