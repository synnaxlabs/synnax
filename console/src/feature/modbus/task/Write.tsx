// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/task/Task.css";

import { channel, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { DataType, deep, errors, id, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Server } from "@/feature/modbus/server";
import { AddressField } from "@/feature/modbus/task/AddressField";
import {
  bind,
  channelExists,
  commandChannel,
  freeNames,
  heldBy,
  writeLocation,
} from "@/feature/modbus/task/bindings";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenWriteChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
import { RegisterField } from "@/feature/modbus/task/Register";
import {
  RegisterMap,
  RegisterMapProvider,
  useOverlaps,
} from "@/feature/modbus/task/RegisterMap";
import {
  deployWriteConfigZ,
  UNSUPPORTED_DATA_TYPES,
  WRITE_CHANNEL_SCHEMAS,
  WRITE_SCHEMAS,
  type WriteChannel,
  type WriteChannelType,
  type WriteSchemas,
} from "@/feature/modbus/task/types";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => <Server.Select />;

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

// Auto-generated channel names keep the released type spellings, so channels created
// before the labels were renamed keep matching.
const NAME_TYPES: Record<WriteChannelType, string> = {
  coil: "coil_output",
  holding_register: "holding_register_output",
  holding_register_bit: "holding_register_bit_output",
};

const commandName = (deviceName: string, channel: WriteChannel) => {
  let s = `${deviceName}_${NAME_TYPES[channel.type]}_${channel.address}`;
  if (channel.type === "holding_register")
    s += `_${new DataType(channel.dataType).toString(true)}`;
  if (channel.type === "holding_register_bit") s += `_${channel.bit}`;
  return `${s}_cmd`;
};

const commandDataType = (channel: WriteChannel): string =>
  channel.type === "holding_register" ? channel.dataType : DataType.UINT8.toString();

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
        dev == null ? undefined : commandName(channel.escapeInvalidName(dev.name), ch)
      }
    >
      <List.Cell>
        <RegisterField path={entry} schemas={WRITE_CHANNEL_SCHEMAS} />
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
        {ch.type === "holding_register" && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={ch.dataType}
          />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
};

const createMapChannel = (type: WriteChannelType, address: number): WriteChannel => ({
  ...WRITE_CHANNEL_SCHEMAS[type].parse({ type, address }),
  key: id.create(),
});

const listItem = Component.renderProp(ChannelListItem);

const map = ({ selected, onSelect }: Task.Views.PortsProps<WriteChannel>) => (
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
  const resolve = (c: WriteChannel) => {
    if (dev == null || c.disabled) return null;
    const bound = commandChannel(dev, c);
    return held(c, bound) ? null : { channel: bound };
  };
  return (
    <RegisterMapProvider>
      <Task.Views.List
        path={path.config.channels}
        createChannel={getOpenWriteChannel}
        contextMenuItems={Task.readChannelContextMenuItem}
        listItem={listItem}
        resolve={resolve}
        map={map}
        columns={COLUMNS}
        checkable
      />
    </RegisterMapProvider>
  );
};

interface Command {
  entry: WriteChannel;
  name: string;
}

// Reuses the channel of an entry, else of its generated command name, only when it has
// the data type of the command, no disabled channel of the task holds it, and no Modbus
// server binds it to a write. A write that overlaps the entry can drop its binding, and
// the Core returns any channel of the name. A typed name never reuses a channel of the
// name, so a taken name fails the deploy.
const retrieveUnbound = async (
  client: Synnax,
  commands: Command[],
  held: (entry: WriteChannel, key: channel.Key) => boolean,
): Promise<Map<string, channel.Key>> => {
  const reused = new Map<string, channel.Key>();
  const own = commands
    .filter(({ entry }) => entry.channel !== 0 && !held(entry, entry.channel))
    .map(({ entry }) => entry.channel);
  const generated = commands.filter(({ entry }) => !primitive.isNonZero(entry.name));
  const [byKey, byName] = await Promise.all([
    own.length === 0 ? [] : client.channels.retrieve(own),
    generated.length === 0
      ? []
      : client.channels.retrieve(generated.map(({ name }) => name)),
  ]);
  if (byKey.length === 0 && byName.length === 0) return reused;
  const servers = await client.modbus.servers.retrieve({});
  const bound = new Set(servers.flatMap(({ writes }) => writes.map((w) => w.channel)));
  for (const { entry, name } of commands) {
    const candidates = [
      byKey.find((f) => f.key === entry.channel),
      primitive.isNonZero(entry.name) ? undefined : byName.find((f) => f.name === name),
    ];
    const ch = candidates.find(
      (c) =>
        c != null &&
        !bound.has(c.key) &&
        !held(entry, c.key) &&
        c.dataType.toString() === commandDataType(entry),
    );
    if (ch == null) continue;
    reused.set(entry.key, ch.key);
    bound.add(ch.key);
  }
  return reused;
};

// The Driver skips a disabled channel, so it keeps its channel and binds no write. Its
// binding would replace the one of an enabled channel that writes the same address.
const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.modbus.servers.retrieve({ key: config.device });
  const bound = new Map<string, channel.Key>();
  const safeName = channel.escapeInvalidName(server.name);
  const missing: Command[] = [];
  const held = heldBy(config.channels.filter((c) => c.disabled));
  for (const entry of config.channels) {
    if (entry.disabled) continue;
    const existing = commandChannel(server, entry);
    if (!held(entry, existing) && (await channelExists(client, existing)))
      bound.set(entry.key, existing);
    else
      missing.push({
        entry,
        name: primitive.isNonZero(entry.name)
          ? entry.name
          : commandName(safeName, entry),
      });
  }
  const reused = await retrieveUnbound(client, missing, held);
  reused.forEach((key, entryKey) => bound.set(entryKey, key));
  const toCreate = missing.filter(({ entry }) => !reused.has(entry.key));
  const generated = toCreate.filter(({ entry }) => !primitive.isNonZero(entry.name));
  const names = await freeNames(
    client,
    generated.map(({ name }) => name),
    ["", "_time"],
  );
  generated.forEach((command, i) => {
    command.name = names[i];
  });
  if (toCreate.length > 0) {
    const indexes = await client.channels.create(
      toCreate.map(({ name }) => ({
        name: `${name}_time`,
        dataType: "timestamp",
        isIndex: true,
      })),
    );
    let commands: channel.Channel[];
    try {
      commands = await client.channels.create(
        toCreate.map(({ entry, name }, i) => ({
          name,
          dataType: commandDataType(entry),
          index: indexes[i].key,
        })),
      );
    } catch (e) {
      // Left in place, the indexes would take their names from a retry.
      await client.channels.delete(indexes.map(({ key }) => key));
      throw errors.fromUnknown(e);
    }
    commands.forEach((ch, i) => bound.set(toCreate[i].entry.key, ch.key));
  }
  config.channels = config.channels.map((c) =>
    c.disabled ? c : { ...c, channel: bound.get(c.key) ?? 0 },
  );
  await bind(client, server, {
    writes: config.channels
      .filter((c) => !c.disabled)
      .map((c) => ({
        location: writeLocation(c),
        channel: c.channel,
      })),
  });
  return [config, server.rack];
};

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "modbus_write",
  onConfigure,
});
