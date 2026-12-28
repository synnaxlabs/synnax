// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, labjack, NotFoundError } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { type closedBounds, deep, errors, id, primitive } from "@synnaxlabs/x";
import { type FC, useState } from "react";

import { Device } from "@/feature/labjack/device";
import { uniqueTerminalsZ } from "@/feature/labjack/task/checks";
import {
  convertPortTypeToWriteChannelType,
  convertWriteChannelTypeToPortType,
} from "@/feature/labjack/task/convertChannelTypeToPortType";
import { Port } from "@/feature/labjack/task/port";
import { PortPicker } from "@/feature/labjack/task/PortPicker";
import { PortsView } from "@/feature/labjack/task/PortsView";
import { SelectWriteChannelType } from "@/feature/labjack/task/SelectWriteChannelType";
import {
  createWriteChannel,
  deployWriteConfigZ,
  WRITE_CHANNEL_SCHEMAS,
  WRITE_SCHEMAS,
  type WriteChannel,
  type WriteChannelType,
  type WriteSchemas,
} from "@/feature/labjack/task/types";
import { useConfigure } from "@/feature/labjack/task/useConfigure";
import { Device as PlatformDevice } from "@/platform/device";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => (
  <>
    <Device.Select />
    <Flex.Box x>
      <Task.Fields.StateUpdateRate />
    </Flex.Box>
  </>
);

/** The name a channel shows by: its command channel's, or the one deploying gives. */
const commandName = (c: WriteChannel, identifier: string): string =>
  primitive.isNonZero(c.cmdChannelName)
    ? c.cmdChannelName
    : `${identifier}_${c.port}_cmd`;

/** The name a channel's state channel shows by. */
const stateName = (c: WriteChannel, identifier: string): string =>
  primitive.isNonZero(c.stateChannelName)
    ? c.stateChannelName
    : `${identifier}_${c.port}_state`;

const portOf = (c: WriteChannel): string =>
  `${convertWriteChannelTypeToPortType(c.type)}/${c.port}`;

interface ChannelListItemProps extends Task.ChannelListItemProps {
  device: Device.View;
}

const COLUMNS: List.Column[] = [
  { name: "Type", width: "24rem", field: true },
  { name: "Port", width: "22rem", field: true },
  { name: "Scale", width: "22rem", field: true },
];

/** The volts that a DAC port gives. */
const DAC_RANGES: Record<Device.Model, closedBounds.ClosedBounds> = {
  [Device.T4_MODEL]: { lower: 0, upper: 5 },
  [Device.T7_MODEL]: { lower: 0, upper: 5 },
  [Device.T8_MODEL]: { lower: 0, upper: 10 },
};

const ChannelListItem = ({ device, ...rest }: ChannelListItemProps) => {
  const { model } = device;
  const identifier = channel.escapeInvalidName(device.identifier);
  const entry = path.config.channels[rest.itemKey];
  const { get, set } = PForm.useContext();
  const item = PForm.useFieldValue(entry);
  const skipped = Task.useSkipped(path.config.channels, rest.itemKey, portOf);
  const { port, type, cmdChannel, stateChannel } = item;
  const [scaling, setScaling] = useState(false);
  const scalePath =
    type === "analog" ? deep.variant(entry, "type", type).scale : undefined;
  const defaultName = commandName(item, identifier);
  const listItem = (
    <Task.Views.ListChannelItem
      {...rest}
      path={entry}
      channel={cmdChannel}
      defaultName={defaultName}
      stateChannel={stateChannel}
      stateDefaultName={stateName(item, identifier)}
      skipped={skipped}
    >
      <List.Cell>
        <PForm.Field<WriteChannelType>
          path={entry.type}
          showLabel={false}
          showHelpText={false}
          onChange={(value) => {
            if (type === value) return;
            const portType = convertWriteChannelTypeToPortType(value);
            const others = get(path.config.channels).value.filter(
              ({ key }) => key !== item.key,
            );
            const port = (
              Port.getOpen(others, model, [portType]) ??
              Device.PORTS[model][portType][0]
            ).key;
            set(entry, moveTo(item, value, port));
          }}
        >
          {selectWriteChannelType}
        </PForm.Field>
      </List.Cell>
      <List.Cell>
        <PForm.Field
          path={entry.port}
          showLabel={false}
          showHelpText={false}
          onChange={(value) => {
            if (port === value) return;
            set(entry, { ...item, port: value });
          }}
        >
          {({ value, onChange, preview }) => (
            <PortPicker<WriteChannel>
              channelsPath={path.config.channels}
              value={value}
              onChange={onChange}
              preview={preview}
              model={model}
              type={convertWriteChannelTypeToPortType(type)}
              channel={item.key}
              name={(c) => commandName(c, identifier)}
            />
          )}
        </PForm.Field>
      </List.Cell>
      <List.Cell>
        {scalePath != null && (
          <Scale.Toggle path={scalePath} open={scaling} onOpenChange={setScaling} />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
  return (
    <>
      {listItem}
      {scaling && scalePath != null && (
        <Scale.Drawer
          path={scalePath}
          channel={cmdChannel}
          stateChannel={stateChannel}
          defaultName={defaultName}
          inputs={path.config.channels}
          unit="V"
          range={DAC_RANGES[model]}
        />
      )}
    </>
  );
};

const selectWriteChannelType = Component.renderProp(SelectWriteChannelType);

/**
 * @returns the channel as one of the type on the port. It keeps each field that the type
 * has, so a digital output drops its scale.
 */
const moveTo = (c: WriteChannel, type: WriteChannelType, port: string): WriteChannel =>
  ({
    ...deep.overrideValidItems(
      createWriteChannel(type),
      c,
      WRITE_CHANNEL_SCHEMAS[type],
    ),
    type,
    port,
  }) as WriteChannel;

/** Creates a channel on the port, of the type the port takes. */
const createChannelOn = (port: Device.AOPort | Device.DOPort): WriteChannel => ({
  ...createWriteChannel(convertPortTypeToWriteChannelType(port.type)),
  key: id.create(),
  port: port.key,
});

/**
 * Creates a copy of the channel with the key, else of the last channel, on the lowest
 * free port of its type, then of the other type. Null when every port is taken.
 */
const createNextChannel = (
  channels: WriteChannel[],
  model: Device.Model,
  copy?: string,
): WriteChannel | null => {
  const template = Task.channelToCopy(channels, copy);
  const preferred =
    template == null
      ? Device.DO_PORT_TYPE
      : convertWriteChannelTypeToPortType(template.type);
  const backup =
    preferred === Device.DO_PORT_TYPE ? Device.AO_PORT_TYPE : Device.DO_PORT_TYPE;
  const port = Port.getOpen(channels, model, [preferred, backup]);
  if (port == null) return null;
  if (template == null) return createChannelOn(port);
  return {
    ...moveTo(template, convertPortTypeToWriteChannelType(port.type), port.key),
    ...Task.WRITE_CHANNEL_OVERRIDE,
    key: id.create(),
  };
};

interface ChannelListProps {
  device: Device.View;
}

const ChannelList = ({ device }: ChannelListProps) => {
  const { model } = device;
  const identifier = channel.escapeInvalidName(device.identifier);
  const properties = Device.useProperties(device.key);
  PForm.useCheck(path.config, uniqueTerminalsZ(model));
  const createChannel = (channels: WriteChannel[], copy?: string) =>
    createNextChannel(channels, model, copy);
  const listItem = ({ key, ...p }: Task.ChannelListItemProps) => (
    <ChannelListItem key={key} {...p} device={device} />
  );
  const map = (p: Task.Views.PortsProps<WriteChannel>) => (
    <PortsView<WriteChannel, Device.AOPort | Device.DOPort>
      {...p}
      model={model}
      ports={[
        ...Device.PORTS[model][Device.AO_PORT_TYPE],
        ...Device.PORTS[model][Device.DO_PORT_TYPE],
      ]}
      create={(_, port) => createChannelOn(port)}
      name={(c) => commandName(c, identifier)}
      compact
    />
  );
  const resolve = (c: WriteChannel) => {
    if (properties == null) return null;
    const pair =
      properties[convertWriteChannelTypeToPortType(c.type)].channels[c.port] ??
      PlatformDevice.ZERO_COMMAND_STATE_PAIR;
    return { cmdChannel: pair.command, stateChannel: pair.state };
  };
  return (
    <Task.Views.List<WriteChannel>
      path={path.config.channels}
      createChannel={createChannel}
      listItem={listItem}
      columns={COLUMNS}
      channelColumns={Task.Views.LIST_WRITE_CHANNEL_COLUMNS}
      checkable
      contextMenuItems={Task.writeChannelContextMenuItems}
      resolve={resolve}
      map={map}
    />
  );
};

const Form: FC = PlatformDevice.wrapTaskForm({
  use: Device.useView,
  resourceID: labjack.device.resourceID,
  useConfigure,
  useNoneSelected: Device.useNoneSelected,
  Content: ChannelList,
});

const onConfigure: Task.OnConfigure<WriteSchemas["config"]> = async (
  client,
  config,
  _name,
  _key,
  openProject,
) => {
  const dev = await Device.retrieveTarget(client, config.device);
  const before = deep.copy(dev.properties);
  PlatformDevice.checkConfigured(dev);
  const identifier = channel.escapeInvalidName(dev.properties.identifier);
  const commandChannelsToCreate: WriteChannel[] = [];
  const stateChannelsToCreate: WriteChannel[] = [];
  for (const channel of Task.firstPerPort(config.channels, portOf)) {
    const key = channel.port;
    const type = convertWriteChannelTypeToPortType(channel.type);
    const existingPair = dev.properties[type].channels[key];
    if (existingPair == null) {
      commandChannelsToCreate.push(channel);
      stateChannelsToCreate.push(channel);
    } else {
      const { state, command } = existingPair;
      try {
        await client.channels.retrieve(state);
      } catch (e) {
        if (NotFoundError.matches(e)) stateChannelsToCreate.push(channel);
        else throw errors.fromUnknown(e);
      }
      try {
        await client.channels.retrieve(command);
      } catch (e) {
        if (NotFoundError.matches(e)) commandChannelsToCreate.push(channel);
        else throw errors.fromUnknown(e);
      }
    }
  }
  if (stateChannelsToCreate.length > 0 || commandChannelsToCreate.length > 0)
    await Task.withNewChannels(client, async (create) => {
      const stateChannels = await Device.createChannels(
        client,
        create,
        stateChannelsToCreate.map((c) => ({
          name: c.stateChannelName,
          defaultName: stateName({ ...c, stateChannelName: "" }, identifier),
          dataType: c.type === "analog" ? "float32" : "uint8",
        })),
        dev.properties,
        openProject,
      );
      stateChannels.forEach((c, i) => {
        const { port, type } = stateChannelsToCreate[i];
        const { channels } = dev.properties[convertWriteChannelTypeToPortType(type)];
        if (port in channels) channels[port].state = c.key;
        else channels[port] = { state: c.key, command: 0 };
      });
      const commandChannels = await Device.createChannels(
        client,
        create,
        commandChannelsToCreate.map((c) => ({
          name: c.cmdChannelName,
          defaultName: commandName({ ...c, cmdChannelName: "" }, identifier),
          dataType: c.type === "analog" ? "float32" : "uint8",
        })),
        dev.properties,
        openProject,
      );
      commandChannels.forEach((c, i) => {
        const { port, type } = commandChannelsToCreate[i];
        const { channels } = dev.properties[convertWriteChannelTypeToPortType(type)];
        if (port in channels) channels[port].command = c.key;
        else channels[port] = { state: 0, command: c.key };
      });
      await Device.writeProperties(client, dev.key, before, dev.properties);
    });

  config.channels = config.channels.map((c) => {
    const pair =
      dev.properties[convertWriteChannelTypeToPortType(c.type)].channels[c.port];
    return { ...c, cmdChannel: pair.command, stateChannel: pair.state };
  });
  return [config, dev.rack];
};

const useRedeployTooltip = (): string =>
  Task.redeployTooltip(
    Scale.useRedeployParts(Scale.keysOf(PForm.useFieldValue(path.config.channels))),
  );

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "labjack_write",
  onConfigure,
  useRedeployTooltip,
});
