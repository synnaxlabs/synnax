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
import { type FC, useState } from "react";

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
import { Scale } from "@/platform/scale";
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
  { name: "Scale", width: "22rem", field: true },
];

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const dev = Server.useFromConfig();
  const overlapping = useOverlaps(path.config.channels, itemKey);
  const planned = Task.usePlannedName(ch.key);
  const [scaling, setScaling] = useState(false);
  const scalable = isVariableDensityReadChannel(ch)
    ? deep.variant(entry, "type", ch.type)
    : undefined;
  const defaultName =
    planned ??
    (dev == null
      ? undefined
      : readChannelName(channel.escapeInvalidName(dev.name), ch));
  const item = (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={defaultName}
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
      <List.Cell>
        {scalable != null && (
          <Scale.Toggle
            path={scalable.scale}
            open={scaling}
            onOpenChange={setScaling}
          />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
  return (
    <>
      {item}
      {scaling && scalable != null && (
        <Scale.Drawer
          path={scalable.scale}
          rawPath={scalable.raw}
          channel={ch.channel}
          defaultName={
            planned ?? (primitive.isNonZero(ch.name) ? ch.name : (defaultName ?? ""))
          }
          channels={path.config.channels}
          tareable
          skipped={ch.disabled}
        />
      )}
    </>
  );
};

const createMapChannel = (type: ReadChannel["type"], address: number): ReadChannel => ({
  ...READ_CHANNEL_SCHEMAS[type].parse({ type, address }),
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
  /** The channel that each enabled read keeps, by key. */
  channels: Map<string, channel.Key>;
  /** The name of the channel that deploying creates for each other read, by key. */
  creates: Map<string, string>;
}

/** @returns the data type and the scale of the value that a channel reads. */
const inputOf = (c: ReadChannel) => ({
  dataType: readDataType(c) ?? DataType.UINT8.toString(),
  scale: isVariableDensityReadChannel(c) ? c.scale : undefined,
});

// The Driver skips a disabled channel, so it keeps its channel and binds no read. Its
// binding would replace the one of an enabled channel that reads the same value. A read
// keeps its own channel when the server binds it to the value, else it takes the first
// stored channel bound to the value. When a disabled channel holds that one, the read
// takes back its own channel, if it stores the data type of the read, or any number for
// a scaled read.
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
  const bound = new Map(
    enabled.map((c) => {
      const reads = readChannels(server, c).map((key) => planner.retrieveVisible(key));
      const ch =
        reads.find((r) => r != null && r.key === c.channel) ??
        reads.find((r) => r?.virtual === false);
      return [c.key, ch ?? null];
    }),
  );
  const keys = new Map(enabled.map((c) => [c.key, bound.get(c.key)?.key ?? 0]));
  const own = new Map(enabled.map((c) => [c.key, planner.retrieve(c.channel)]));
  planner.readNames(enabled.filter((c) => !primitive.isNonZero(c.name)).map(nameOf));
  const plan: ReadPlan = { channels: new Map(), creates: new Map() };
  const keeps = (c: ReadChannel): channel.Channel | null => {
    if (!held(c, keys.get(c.key) ?? 0)) return bound.get(c.key) ?? null;
    const mine = own.get(c.key) ?? null;
    if (mine == null || mine.virtual || held(c, mine.key)) return null;
    const { dataType, scale } = inputOf(c);
    const type = mine.dataType.toString();
    const fits = scale == null ? type === dataType : Scale.holdsScaled(type);
    return fits ? mine : null;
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
  const [plan] = Task.useChannelPlans(
    [{ key: dev?.key, name: dev?.name, reads: dev?.reads, channels }],
    (planner) => (dev == null ? [] : [planReads(planner, dev, channels)]),
  );
  const resolve = (c: ReadChannel) => {
    if (dev == null || c.disabled) return null;
    // Another task can read the same value, so an entry keeps a channel bound to it.
    const reads = readChannels(dev, c);
    if (reads.length === 0) return { channel: 0 };
    if (reads.includes(c.channel))
      return held(c, c.channel) ? null : { channel: c.channel };
    if (plan == null) return null;
    const planned = plan.channels.get(c.key) ?? 0;
    return held(c, planned) ? null : { channel: planned };
  };
  return (
    <Task.PlannedNames value={plan?.creates ?? NO_NAMES}>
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
    </Task.PlannedNames>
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
  await Task.withNewChannels(client, async (create) => {
    const channels = await create(
      toCreate.map((c) => ({
        name: plan.creates.get(c.key) ?? "",
        dataType: Scale.newChannelDataType(inputOf(c)),
      })),
    );
    channels.forEach((ch, i) => bound.set(toCreate[i].key, ch.key));
    enabled.forEach((c) => {
      c.channel = bound.get(c.key) ?? 0;
    });
    await bind(client, server, {
      reads: enabled.map((c) => ({ location: readLocation(c), channel: c.channel })),
    });
  });
  return [config, server.rack];
};

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(path.config.channels)), {
    deploysDevice: true,
  });

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "modbus_read",
  onConfigure,
  inputs: ({ channels }) => Task.readInputs(channels),
  useRedeployTooltip,
});
