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
import { digitalOutputName, digitalOutputStateName } from "@/feature/ni/task/ports";
import { LinesView } from "@/feature/ni/task/PortsView";
import {
  deployDigitalWriteConfigZ,
  DIGITAL_WRITE_SCHEMAS,
  type digitalWriteConfigZ,
  type DigitalWriteSchemas,
  type DOChannel,
} from "@/feature/ni/task/types";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Device as PlatformDevice } from "@/platform/device";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<DigitalWriteSchemas>>();

const Properties = () => (
  <Flex.Box x>
    <Task.Fields.ExecutionRate />
    <Task.Fields.StateUpdateRate />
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
      channel={ch.cmdChannel}
      defaultName={device == null ? undefined : digitalOutputName(ch, device)}
      stateChannel={ch.stateChannel}
      stateDefaultName={device == null ? undefined : digitalOutputStateName(ch, device)}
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
    "digitalOutput",
  );
  PForm.useCheck(root.config, digitalHardwareZ(devices ?? [], "output"));
  const resolve = (ch: DOChannel) => {
    const dev = devices?.find(({ key }) => key === ch.device);
    if (dev == null) return null;
    const pair =
      dev.channels.channels[getDigitalChannelDeviceKey(ch)] ??
      PlatformDevice.ZERO_COMMAND_STATE_PAIR;
    return { cmdChannel: pair.command, stateChannel: pair.state };
  };
  const map =
    devices != null && devices.some(({ hardware }) => hardware != null)
      ? (props: Task.Views.PortsProps<DOChannel>) => (
          <LinesView<DOChannel>
            {...props}
            devices={devices}
            direction="output"
            create={(channels, placement) =>
              Channel.createNextDO(channels, placement, devices)
            }
            name={digitalOutputName}
          />
        )
      : undefined;
  return (
    <Task.Views.List<DOChannel>
      path={root.config.channels}
      createChannel={(channels, copy) =>
        Channel.createNextDO(channels, { copy }, devices)
      }
      listItem={listItem}
      columns={LINE_COLUMNS}
      channelColumns={Task.Views.LIST_WRITE_CHANNEL_COLUMNS}
      checkable
      contextMenuItems={Task.writeChannelContextMenuItems}
      resolve={resolve}
      map={map}
    />
  );
};

const configureDevice = async (
  client: Synnax,
  dev: Device.Target<"digitalOutput">,
  channels: DOChannel[],
): Promise<void> => {
  const dout = dev.channels;
  const before = deep.copy(dout);
  let modified = false;
  let shouldCreateStateIndex = primitive.isZero(dout.stateIndex);
  if (!shouldCreateStateIndex)
    try {
      await client.channels.retrieve(dout.stateIndex);
    } catch (e) {
      if (NotFoundError.matches(e)) shouldCreateStateIndex = true;
      else throw errors.fromUnknown(e);
    }
  const identifier = channel.escapeInvalidName(dev.identifier ?? "");
  try {
    if (shouldCreateStateIndex) {
      modified = true;
      const stateIndex = await client.channels.create({
        name: `${identifier}_do_state_time`,
        dataType: "timestamp",
        isIndex: true,
      });
      dout.stateIndex = stateIndex.key;
      for (const pair of Object.values(dout.channels)) pair.state = 0;
    }
    const commandsToCreate: DOChannel[] = [];
    const statesToCreate: DOChannel[] = [];
    for (const channel of Task.firstPerPort(channels, getDigitalChannelDeviceKey)) {
      const key = getDigitalChannelDeviceKey(channel);
      const exPair = dout.channels[key];
      if (exPair == null) {
        commandsToCreate.push(channel);
        statesToCreate.push(channel);
      } else {
        const { state, command } = exPair;
        try {
          await client.channels.retrieve(state);
        } catch (e) {
          if (NotFoundError.matches(e)) statesToCreate.push(channel);
          else throw errors.fromUnknown(e);
        }
        try {
          await client.channels.retrieve(command);
        } catch (e) {
          if (NotFoundError.matches(e)) commandsToCreate.push(channel);
          else throw errors.fromUnknown(e);
        }
      }
    }
    if (commandsToCreate.length > 0) {
      modified = true;
      const commandIndexes = await client.channels.create(
        commandsToCreate.map((c) => ({
          name: `${digitalOutputName(c, dev)}_time`,
          dataType: "timestamp",
          isIndex: true,
        })),
      );
      // Left in place, the new indexes would take their names from a retry.
      const commands = await client.channels
        .create(
          commandsToCreate.map((c, i) => ({
            name: digitalOutputName(c, dev),
            index: commandIndexes[i].key,
            dataType: "uint8",
          })),
        )
        .catch(async (e: unknown) => {
          await client.channels
            .delete(commandIndexes.map(({ key }) => key))
            .catch(console.error);
          throw errors.fromUnknown(e);
        });
      commands.forEach((s, i) => {
        const key = getDigitalChannelDeviceKey(commandsToCreate[i]);
        if (!(key in dout.channels)) dout.channels[key] = { state: 0, command: s.key };
        else dout.channels[key].command = s.key;
      });
    }
    if (statesToCreate.length > 0) {
      modified = true;
      const states = await client.channels.create(
        statesToCreate.map((c) => ({
          name: digitalOutputStateName(c, dev),
          index: dout.stateIndex,
          dataType: "uint8",
        })),
      );
      states.forEach((s, i) => {
        const key = getDigitalChannelDeviceKey(statesToCreate[i]);
        if (!(key in dout.channels)) dout.channels[key] = { state: s.key, command: 0 };
        else dout.channels[key].state = s.key;
      });
    }
  } finally {
    if (modified)
      await Device.writeChannels(client, dev.key, "digitalOutput", before, dout);
  }
};

const onConfigure: Task.OnConfigure<typeof digitalWriteConfigZ> = async (
  client,
  config,
) => {
  const keys = unique.unique(
    config.channels.map((c) => c.device).filter((key) => key != null),
  );
  if (keys.length === 0) throw new Error("No devices selected");
  const targets = await Device.retrieveTargets(client, keys, "digitalOutput");
  PlatformDevice.checkFound(keys, targets);
  for (const dev of targets) {
    PlatformDevice.checkConfigured(dev);
    await configureDevice(
      client,
      dev,
      config.channels.filter((c) => c.device === dev.key),
    );
  }
  config.channels = config.channels.map((c) => {
    const dev = targets.find(({ key }) => key === c.device);
    const pair = dev?.channels.channels[getDigitalChannelDeviceKey(c)];
    if (pair == null) return c;
    return { ...c, cmdChannel: pair.command, stateChannel: pair.state };
  });
  return [config, targets[0].rack];
};

export const DigitalWrite = Task.wrapForm({
  Properties,
  Form,
  schemas: DIGITAL_WRITE_SCHEMAS,
  deployConfigZ: deployDigitalWriteConfigZ,
  onConfigure,
  type: "ni_digital_write",
  useRedeployTooltip: ICD.useDeviceRedeployTooltip,
});
