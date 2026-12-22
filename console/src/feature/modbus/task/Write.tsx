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
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { List } from "@synnaxlabs/lyra/list";
import { Synnax as PSynnax } from "@synnaxlabs/pluto";
import { DataType, deep, errors, id, primitive } from "@synnaxlabs/x";
import { type FC, useState } from "react";

import { Server } from "@/feature/modbus/server";
import { AddressField } from "@/feature/modbus/task/AddressField";
import {
  bind,
  commandChannel,
  heldBy,
  writeLocation,
} from "@/feature/modbus/task/bindings";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenWriteChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
import { PlannedNames, usePlannedName } from "@/feature/modbus/task/plannedNames";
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
  const planned = usePlannedName(ch.key);
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={
        planned ??
        (dev == null ? undefined : commandName(channel.escapeInvalidName(dev.name), ch))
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

interface WritePlan {
  /** The command channel that each enabled write keeps, by key. */
  channels: Map<string, channel.Key>;
  /** The name of the command channel that deploying creates for each other write. */
  creates: Map<string, string>;
}

// The Driver skips a disabled channel, so it keeps its channel and binds no write. Its
// binding would replace the one of an enabled channel that writes the same address. A
// write without a binding reuses its own channel, else the channel of its generated
// name, only when it has the data type of the command, no disabled channel of the task
// holds it, and no Modbus server binds it to a write. A write that overlaps the entry
// can drop its binding, and the Core returns any channel of the name. A typed name
// never reuses a channel of the name, so a taken name fails the deploy.
const planCommands = (
  planner: Task.Planner,
  server: modbus.server.Server,
  channels: WriteChannel[],
  bound: ReadonlySet<channel.Key>,
  named: channel.Channel[],
): WritePlan => {
  const safeName = channel.escapeInvalidName(server.name);
  const enabled = channels.filter((c) => !c.disabled);
  const held = heldBy(channels.filter((c) => c.disabled));
  const generated = (c: WriteChannel) => !primitive.isNonZero(c.name);
  const keys = new Map(enabled.map((c) => [c.key, commandChannel(server, c)]));
  const existing = new Map(
    enabled.map((c) => [c.key, planner.retrieve(keys.get(c.key) ?? 0)]),
  );
  const own = new Map(enabled.map((c) => [c.key, planner.retrieve(c.channel)]));
  planner.readNames(enabled.filter(generated).map((c) => commandName(safeName, c)));
  const plan: WritePlan = { channels: new Map(), creates: new Map() };
  const taken = new Set(bound);
  const missing: WriteChannel[] = [];
  for (const c of enabled) {
    const ch = existing.get(c.key);
    if (ch != null && !held(c, ch.key)) plan.channels.set(c.key, ch.key);
    else missing.push(c);
  }
  for (const c of missing) {
    const candidates = [
      held(c, c.channel) ? null : own.get(c.key),
      generated(c) ? named.find((f) => f.name === commandName(safeName, c)) : null,
    ];
    const reused = candidates.find(
      (ch) =>
        ch != null &&
        !taken.has(ch.key) &&
        !held(c, ch.key) &&
        ch.dataType.toString() === commandDataType(c),
    );
    if (reused != null) {
      plan.channels.set(c.key, reused.key);
      taken.add(reused.key);
    } else
      plan.creates.set(
        c.key,
        generated(c)
          ? planner.claim(commandName(safeName, c), {
              variant: "command",
              dataType: commandDataType(c),
              held: taken,
            })
          : c.name,
      );
  }
  return plan;
};

/** Plans the command channel of each enabled write, as deploying gives it. */
const planWrites = async (
  client: Synnax,
  server: modbus.server.Server,
  channels: WriteChannel[],
  signal?: AbortSignal,
): Promise<WritePlan> => {
  const safeName = channel.escapeInvalidName(server.name);
  const names = channels
    .filter((c) => !c.disabled && !primitive.isNonZero(c.name))
    .map((c) => commandName(safeName, c));
  const [servers, named] = await Promise.all([
    client.modbus.servers.retrieve({}),
    names.length === 0 ? [] : client.channels.retrieve(names),
  ]);
  signal?.throwIfAborted();
  const bound = new Set(servers.flatMap(({ writes }) => writes.map((w) => w.channel)));
  return await Task.planChannels(
    client,
    (planner) => planCommands(planner, server, channels, bound, named),
    signal,
  );
};

const NO_NAMES: ReadonlyMap<string, string> = new Map();

const Form: FC = () => {
  const client = PSynnax.use();
  const dev = Server.useFromConfig();
  const channels = PForm.useFieldValue(path.config.channels);
  const held = heldBy(channels);
  const resolve = (c: WriteChannel) => {
    if (dev == null || c.disabled) return null;
    const bound = commandChannel(dev, c);
    return held(c, bound) ? null : { channel: bound };
  };
  const [names, setNames] = useState<ReadonlyMap<string, string>>(NO_NAMES);
  useAsyncEffect(
    async (signal) => {
      setNames(NO_NAMES);
      if (client == null || dev == null) return;
      try {
        const plan = await planWrites(client, dev, channels, signal);
        if (!signal.aborted) setNames(plan.creates);
      } catch (e) {
        if (signal.aborted) return;
        throw errors.fromUnknown(e);
      }
    },
    [
      client,
      dev?.key,
      dev?.name,
      JSON.stringify(dev?.writes),
      JSON.stringify(channels),
    ],
  );
  return (
    <PlannedNames value={names}>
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
    </PlannedNames>
  );
};

const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
) => {
  if (config.device == null) throw new Error("Select a server for the task");
  const server = await client.modbus.servers.retrieve({ key: config.device });
  const plan = await planWrites(client, server, config.channels);
  const bound = new Map(plan.channels);
  const toCreate = config.channels.filter((c) => plan.creates.has(c.key));
  if (toCreate.length > 0) {
    const names = toCreate.map((c) => plan.creates.get(c.key) ?? "");
    const created: channel.Key[] = [];
    const indexes = await Task.createIndexes(
      client,
      names.map((name) => `${name}_time`),
      created,
    );
    try {
      const commands = await Task.createChannels(
        client,
        toCreate.map((c, i) => ({
          name: names[i],
          dataType: commandDataType(c),
          index: indexes[i],
        })),
      );
      commands.forEach((key, i) => bound.set(toCreate[i].key, key));
    } catch (e) {
      // Left in place, the indexes would take their names from a retry.
      if (created.length > 0)
        await client.channels.delete(created).catch(console.error);
      throw errors.fromUnknown(e);
    }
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
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
