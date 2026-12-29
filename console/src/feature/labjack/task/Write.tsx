// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, labjack, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { deep, id, primitive } from "@synnaxlabs/x";
import { type FC, useState } from "react";
import type { z } from "zod";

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
      <Task.FolderField />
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

interface ChannelListItemProps extends Task.ChannelListItemProps {
  device: Device.View;
}

const COLUMNS: List.Column[] = [
  { name: "Type", width: "24rem", field: true },
  { name: "Port", width: "22rem", field: true },
  { name: "Scale", width: "22rem", field: true },
];

const ChannelListItem = ({ device, ...rest }: ChannelListItemProps) => {
  const { model } = device;
  const identifier = channel.escapeInvalidName(device.identifier);
  const entry = path.config.channels[rest.itemKey];
  const { get, set } = PForm.useContext();
  const item = PForm.useFieldValue(entry);
  const { port, type, cmdChannel, stateChannel, disabled } = item;
  const [scaling, setScaling] = useState(false);
  const scalePath =
    type === "analog" ? deep.variant(entry, "type", type).scale : undefined;
  const defaultName = Task.usePlannedChannelName(
    entry.cmdChannel,
    commandName(item, identifier),
  );
  const stateDefaultName = Task.usePlannedChannelName(
    entry.stateChannel,
    stateName(item, identifier),
  );
  const listItem = (
    <Task.Views.ListChannelItem
      {...rest}
      path={entry}
      channel={cmdChannel}
      defaultName={defaultName}
      stateChannel={stateChannel}
      stateDefaultName={stateDefaultName}
      skipped={disabled}
      selectable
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
          channels={path.config.channels}
          unit="V"
          range={Device.DAC_RANGES[model]}
        />
      )}
    </>
  );
};

const selectWriteChannelType = Component.renderProp(SelectWriteChannelType);

/**
 * @returns the channel as one of the type on the port. It keeps each field that the
 * type has, so a digital output drops its scale.
 */
const moveTo = (
  c: WriteChannel,
  type: WriteChannelType,
  port: string,
): WriteChannel => ({
  ...deep.overrideValidItems(createWriteChannel(type), c, WRITE_CHANNEL_SCHEMAS[type]),
  type,
  port,
});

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
  return (
    <Task.Views.List<WriteChannel>
      path={path.config.channels}
      createChannel={createChannel}
      listItem={listItem}
      columns={COLUMNS}
      channelColumns={Task.Views.LIST_WRITE_CHANNEL_COLUMNS}
      checkable
      contextMenuItems={Task.writeChannelContextMenuItems}
      resolve={null}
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

const checkDevice = async (
  client: Synnax,
  config: z.infer<WriteSchemas["config"]>,
): Promise<void> => {
  const dev = await Device.retrieveTarget(client, config.device);
  PlatformDevice.checkConfigured(dev);
  Task.assertPasses(uniqueTerminalsZ(dev.model), config);
};

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(path.config.channels)));

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "labjack_write",
  checkDevice,
  useRedeployTooltip,
});
