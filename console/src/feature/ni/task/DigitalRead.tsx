// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, NotFoundError, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, errors, primitive, unique } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { Channel } from "@/feature/ni/task/channel";
import { digitalHardwareZ } from "@/feature/ni/task/checks";
import {
  getDigitalChannelDeviceKey,
  getDigitalChannelTaskKey,
} from "@/feature/ni/task/getDigitalChannelDeviceKey";
import { LINE_COLUMNS, LineCells } from "@/feature/ni/task/PortLine";
import { digitalInputName } from "@/feature/ni/task/ports";
import { LinesView } from "@/feature/ni/task/PortsView";
import {
  deployDigitalReadConfigZ,
  type DIChannel,
  DIGITAL_READ_SCHEMAS,
  type digitalReadConfigZ,
  type DigitalReadSchemas,
} from "@/feature/ni/task/types";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Device as PlatformDevice } from "@/platform/device";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<DigitalReadSchemas>>();

const Properties = () => (
  <Flex.Box x wrap>
    <Task.Fields.SampleRate />
    <Task.Fields.StreamRate />
  </Flex.Box>
);

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = root.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const skipped = Task.useSkipped(
    root.config.channels,
    itemKey,
    getDigitalChannelTaskKey,
  );
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={device == null ? undefined : digitalInputName(ch, device)}
      skipped={skipped}
    >
      <LineCells path={entry} />
    </Task.Views.ListChannelItem>
  );
};

const listItem = Component.renderProp(ChannelListItem);

const Form: FC = () => {
  const devices = Device.useTargets(
    Task.useChannelDeviceKeys(root.config.channels),
    "digitalInput",
  );
  PForm.useCheck(root.config, digitalHardwareZ(devices ?? [], "input"));
  const resolve = (ch: DIChannel) => {
    const dev = devices?.find(({ key }) => key === ch.device);
    if (dev == null) return null;
    return { channel: dev.channels.channels[getDigitalChannelDeviceKey(ch)] ?? 0 };
  };
  const map =
    devices != null && devices.some(({ hardware }) => hardware != null)
      ? (props: Task.Views.PortsProps<DIChannel>) => (
          <LinesView<DIChannel>
            {...props}
            devices={devices}
            direction="input"
            create={(channels, placement) =>
              Channel.createNextDI(channels, placement, devices)
            }
            name={digitalInputName}
          />
        )
      : undefined;
  return (
    <Task.Views.List<DIChannel>
      path={root.config.channels}
      // A new row takes the device of the last row, whatever row is selected.
      createChannel={(channels) => Channel.createNextDI(channels, {}, devices)}
      listItem={listItem}
      columns={LINE_COLUMNS}
      checkable
      contextMenuItems={Task.readChannelContextMenuItem}
      resolve={resolve}
      map={map}
    />
  );
};

const configureDevice = async (
  client: Synnax,
  dev: Device.Target<"digitalInput">,
  channels: DIChannel[],
): Promise<void> => {
  const di = dev.channels;
  const before = deep.copy(di);
  let modified = false;
  let shouldCreateIndex = primitive.isZero(di.index);
  if (!shouldCreateIndex)
    try {
      await client.channels.retrieve(di.index);
    } catch (e) {
      if (NotFoundError.matches(e)) shouldCreateIndex = true;
      else throw errors.fromUnknown(e);
    }
  const identifier = channel.escapeInvalidName(dev.identifier ?? "");
  try {
    if (shouldCreateIndex) {
      modified = true;
      const index = await client.channels.create({
        name: `${identifier}_di_time`,
        dataType: "timestamp",
        isIndex: true,
      });
      di.index = index.key;
      di.channels = {};
    }
    const toCreate: DIChannel[] = [];
    for (const channel of Task.firstPerPort(channels, getDigitalChannelDeviceKey)) {
      const exKey = di.channels[getDigitalChannelDeviceKey(channel)];
      if (primitive.isZero(exKey)) toCreate.push(channel);
      else
        try {
          await client.channels.retrieve(exKey.toString());
        } catch (e) {
          if (NotFoundError.matches(e)) toCreate.push(channel);
          else throw errors.fromUnknown(e);
        }
    }
    if (toCreate.length > 0) {
      modified = true;
      const created = await client.channels.create(
        toCreate.map((c) => ({
          name: digitalInputName(c, dev),
          dataType: "uint8",
          index: di.index,
        })),
      );
      created.forEach((c, i) => {
        di.channels[getDigitalChannelDeviceKey(toCreate[i])] = c.key;
      });
    }
  } finally {
    if (modified)
      await Device.writeChannels(client, dev.key, "digitalInput", before, di);
  }
};

const onConfigure: Task.OnConfigure<typeof digitalReadConfigZ> = async (
  client,
  config,
) => {
  const keys = unique.unique(
    config.channels.map((c) => c.device).filter((key) => key != null),
  );
  if (keys.length === 0) throw new Error("No devices selected");
  const targets = await Device.retrieveTargets(client, keys, "digitalInput");
  PlatformDevice.checkFound(keys, targets);
  for (const dev of targets) {
    PlatformDevice.checkConfigured(dev);
    await configureDevice(
      client,
      dev,
      config.channels.filter((c) => c.device === dev.key),
    );
  }
  config.channels.forEach((c) => {
    const dev = targets.find(({ key }) => key === c.device);
    if (dev != null) c.channel = dev.channels.channels[getDigitalChannelDeviceKey(c)];
  });
  return [config, targets[0].rack];
};

export const DigitalRead = Task.wrapForm({
  Properties,
  Form,
  schemas: DIGITAL_READ_SCHEMAS,
  deployConfigZ: deployDigitalReadConfigZ,
  onConfigure,
  type: "ni_digital_read",
});
