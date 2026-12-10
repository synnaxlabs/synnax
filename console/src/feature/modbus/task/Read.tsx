// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/task/Task.css";

import { channel, type modbus, type Synnax } from "@synnaxlabs/client";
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
  channelExists,
  freeNames,
  heldBy,
  readChannel,
  readLocation,
} from "@/feature/modbus/task/bindings";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenReadChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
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
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={
        dev == null
          ? undefined
          : readChannelName(channel.escapeInvalidName(dev.name), ch)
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

const Form: FC = () => {
  const dev = Server.useFromConfig();
  const channels = PForm.useFieldValue(path.config.channels);
  const held = heldBy(channels);
  const resolve = (c: ReadChannel) => {
    if (dev == null || c.disabled) return null;
    const bound = readChannel(dev, c);
    return held(c, bound) ? null : { channel: bound };
  };
  return (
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
  );
};

// A task keeps the index of the reads it bound before. A task with none takes the index
// of the first read on the server, as the tasks of a legacy device shared its index.
const retrieveIndex = async (
  client: Synnax,
  { reads }: modbus.server.Server,
  channels: ReadChannel[],
): Promise<channel.Key | null> => {
  const own = new Set(channels.map((c) => c.channel).filter((k) => k !== 0));
  const index = (reads.find((b) => own.has(b.channel)) ?? reads.at(0))?.index;
  if (index == null || !(await channelExists(client, index))) return null;
  return index;
};

// A read takes back its own channel when it has the index and data type of the read,
// and no other channel holds it.
const retrieveOwn = async (
  client: Synnax,
  c: ReadChannel,
  index: channel.Key,
  held: (entry: ReadChannel, key: channel.Key) => boolean,
): Promise<channel.Key> => {
  if (held(c, c.channel) || !(await channelExists(client, c.channel))) return 0;
  const own = await client.channels.retrieve(c.channel);
  const dataType = readDataType(c) ?? DataType.UINT8.toString();
  return own.index === index && own.dataType.toString() === dataType ? own.key : 0;
};

// The Driver skips a disabled channel, so it keeps its channel and binds no read. Its
// binding would replace the one of an enabled channel that reads the same value.
const onConfigure: Task.OnConfigure<ReadSchemas["config"]> = async (client, config) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.modbus.servers.retrieve({ key: config.device });
  const enabled = config.channels.filter((c) => !c.disabled);
  if (enabled.length === 0) return [config, server.rack];
  const safeName = channel.escapeInvalidName(server.name);
  let index = await retrieveIndex(client, server, config.channels);
  let createdIndex = false;
  if (index == null) {
    const created = await client.channels.create({
      name: `${safeName}_time`,
      dataType: "timestamp",
      isIndex: true,
    });
    index = created.key;
    createdIndex = true;
  }
  const bound = new Map<string, channel.Key>();
  const toCreate: ReadChannel[] = [];
  const held = heldBy(config.channels.filter((c) => c.disabled));
  for (const c of enabled) {
    let existing = readChannel(server, c, index);
    if (held(c, existing)) existing = await retrieveOwn(client, c, index, held);
    if (await channelExists(client, existing)) bound.set(c.key, existing);
    else toCreate.push(c);
  }
  if (toCreate.length > 0) {
    let channels: channel.Channel[];
    try {
      const generated = toCreate.filter((c) => !primitive.isNonZero(c.name));
      const names = await freeNames(
        client,
        generated.map((c) => readChannelName(safeName, c)),
      );
      channels = await client.channels.create(
        toCreate.map((c) => ({
          name: primitive.isNonZero(c.name) ? c.name : names[generated.indexOf(c)],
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
    reads: enabled.map((c) => ({
      location: readLocation(c),
      index,
      channel: c.channel,
    })),
  });
  return [config, server.rack];
};

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  type: "modbus_read",
  onConfigure,
});
