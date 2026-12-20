// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type ni, NotFoundError, type Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep, errors, primitive, unique } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { AOChannelForm } from "@/feature/ni/task/AOChannelForm";
import { Channel } from "@/feature/ni/task/channel";
import { analogWriteHardwareZ } from "@/feature/ni/task/checks";
import { DetailsTitle as Title } from "@/feature/ni/task/DetailsTitle";
import {
  ANALOG_OUTPUT,
  analogOutputStateName,
  holdState,
} from "@/feature/ni/task/ports";
import { PortsView } from "@/feature/ni/task/PortsView";
import {
  ANALOG_WRITE_SCHEMAS,
  type analogWriteConfigZ,
  type AnalogWriteSchemas,
  AO_CHANNEL_TYPE_ICONS,
  AO_CHANNEL_TYPE_NAMES,
  type AOChannel,
  deployAnalogWriteConfigZ,
  isGenerated,
} from "@/feature/ni/task/types";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Device as PlatformDevice } from "@/platform/device";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<AnalogWriteSchemas>>();

// Each device has its own ports.
const portOf = (c: AOChannel): string => `${c.device}/${c.port}`;

type CommandedChannel = Exclude<AOChannel, ni.AOFuncGenChannel>;

const isCommanded = (c: AOChannel): c is CommandedChannel => !isGenerated(c);

const contextMenuItems = (props: Task.ContextMenuItemProps<AOChannel>) => {
  const channel = props.channels.find(({ key }) => key === props.keys[0]);
  if (channel == null || isGenerated(channel)) return null;
  return Task.writeChannelContextMenuItems(props);
};

const Properties = () => (
  <Flex.Box x>
    <Task.Fields.ExecutionRate />
    <Task.Fields.StateUpdateRate />
  </Flex.Box>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = root.config.channels[itemKey];
  const item = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const skipped = Task.useSkipped(root.config.channels, itemKey, portOf, isCommanded);
  if (item == null) return null;
  const Icon = AO_CHANNEL_TYPE_ICONS[item.type];
  const names = isGenerated(item)
    ? {}
    : {
        channel: item.cmdChannel,
        defaultName: device == null ? undefined : ANALOG_OUTPUT.name(item, device),
        stateChannel: item.stateChannel,
        stateDefaultName:
          device == null ? undefined : analogOutputStateName(item, device),
      };
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      {...names}
      port={item.port}
      skipped={skipped}
      portMaxChars={2}
      path={entry}
      icon={{ icon: <Icon />, name: AO_CHANNEL_TYPE_NAMES[item.type] }}
    />
  );
};

const ChannelDetails = ({ path }: Task.Views.DetailsProps<AOChannel>) => {
  const type = PForm.useFieldValue(path.type);
  return <AOChannelForm type={type} path={path} channelsPath={root.config.channels} />;
};

const channelDetails = Component.renderProp(ChannelDetails);

const DetailsTitle = ({ path }: Task.Views.DetailsProps<AOChannel>) => {
  const value = PForm.useFieldValue(path);
  const channels = PForm.useFieldValue(root.config.channels);
  const device = useChannelDevice(path);
  const own = channels.filter((c) => c.device === value.device);
  const skipped = Task.useSkipped(root.config.channels, value.key, portOf, isCommanded);
  const Icon = AO_CHANNEL_TYPE_ICONS[value.type];
  return (
    <Title
      port={{
        label: String(value.port),
        state: holdState(ANALOG_OUTPUT, own, value, device?.hardware),
        disabled: value.disabled,
      }}
      type={{ icon: <Icon />, name: AO_CHANNEL_TYPE_NAMES[value.type] }}
      name={
        isGenerated(value)
          ? undefined
          : {
              channel: value.cmdChannel,
              path: deep.variant(path, "type", value.type).cmdChannelName,
              defaultName:
                device == null ? undefined : ANALOG_OUTPUT.name(value, device),
            }
      }
      skipped={skipped}
      model={device?.model}
    />
  );
};

const detailsTitle = Component.renderProp(DetailsTitle);
const channelListItem = Component.renderProp(ChannelListItem);

const deviceOf = (c: AOChannel) => c.device;

const Form: FC = () => {
  const devices = Device.useTargets(
    Task.useChannelDeviceKeys(root.config.channels),
    "analogOutput",
  );
  PForm.useCheck(root.config, analogWriteHardwareZ(devices ?? []));
  const resolve = (ch: AOChannel) => {
    const dev = devices?.find(({ key }) => key === ch.device);
    if (dev == null || isGenerated(ch)) return null;
    const pair =
      dev.channels.channels[ch.port.toString()] ??
      PlatformDevice.ZERO_COMMAND_STATE_PAIR;
    return { cmdChannel: pair.command, stateChannel: pair.state };
  };
  const ports =
    devices != null && devices.some(({ hardware }) => hardware != null)
      ? (props: Task.Views.PortsProps<AOChannel>) => (
          <PortsView<AOChannel>
            {...props}
            kind={ANALOG_OUTPUT}
            devices={devices}
            deviceOf={deviceOf}
            create={(channels, device, port) =>
              Channel.createNextAO(channels, { device, port }, devices)
            }
            rack={devices[0].rack}
          />
        )
      : undefined;
  return (
    <Task.Views.ListAndDetails<AOChannel>
      path={root.config.channels}
      listItem={channelListItem}
      details={channelDetails}
      detailsTitle={detailsTitle}
      createChannel={(channels, copy) =>
        Channel.createNextAO(channels, { copy }, devices)
      }
      contextMenuItems={contextMenuItems}
      resolve={resolve}
      ports={ports}
    />
  );
};

const configureDevice = async (
  client: Synnax,
  dev: Device.Target<"analogOutput">,
  commanded: CommandedChannel[],
): Promise<void> => {
  const ao = dev.channels;
  const before = deep.copy(ao);
  let modified = false;
  let shouldCreateStateIndex = primitive.isZero(ao.stateIndex);
  if (!shouldCreateStateIndex)
    try {
      await client.channels.retrieve(ao.stateIndex);
    } catch (e) {
      if (NotFoundError.matches(e)) shouldCreateStateIndex = true;
      else throw errors.fromUnknown(e);
    }
  const identifier = channel.escapeInvalidName(dev.identifier ?? "");
  try {
    if (shouldCreateStateIndex) {
      modified = true;
      const stateIndex = await client.channels.create({
        name: `${identifier}_ao_state_time`,
        dataType: "timestamp",
        isIndex: true,
      });
      ao.stateIndex = stateIndex.key;
      for (const pair of Object.values(ao.channels)) pair.state = 0;
    }
    const commandsToCreate: CommandedChannel[] = [];
    const statesToCreate: CommandedChannel[] = [];
    for (const channel of Task.firstPerPort(commanded, portOf)) {
      const exPair = ao.channels[channel.port.toString()];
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
    if (statesToCreate.length > 0) {
      modified = true;
      const states = await client.channels.create(
        statesToCreate.map((c) => ({
          name: analogOutputStateName(c, dev),
          index: ao.stateIndex,
          dataType: "float32",
        })),
      );
      states.forEach((s, i) => {
        const key = statesToCreate[i].port.toString();
        if (!(key in ao.channels)) ao.channels[key] = { state: s.key, command: 0 };
        else ao.channels[key].state = s.key;
      });
    }
    if (commandsToCreate.length > 0) {
      modified = true;
      const commandIndexes = await client.channels.create(
        commandsToCreate.map((c) => ({
          name: primitive.isNonZero(c.cmdChannelName)
            ? `${c.cmdChannelName}_time`
            : `${identifier}_ao_${c.port}_cmd_time`,
          dataType: "timestamp",
          isIndex: true,
        })),
      );
      // Left in place, the new indexes would take their names from a retry.
      const commands = await client.channels
        .create(
          commandsToCreate.map((c, i) => ({
            name: ANALOG_OUTPUT.name(c, dev),
            index: commandIndexes[i].key,
            dataType: "float32",
          })),
        )
        .catch(async (e: unknown) => {
          await client.channels
            .delete(commandIndexes.map(({ key }) => key))
            .catch(console.error);
          throw errors.fromUnknown(e);
        });
      commands.forEach((s, i) => {
        const key = commandsToCreate[i].port.toString();
        if (!(key in ao.channels)) ao.channels[key] = { state: 0, command: s.key };
        else ao.channels[key].command = s.key;
      });
    }
  } finally {
    if (modified)
      await Device.writeChannels(client, dev.key, "analogOutput", before, ao);
  }
};

const onConfigure: Task.OnConfigure<typeof analogWriteConfigZ> = async (
  client,
  config,
) => {
  const keys = unique.unique(
    config.channels.map((c) => c.device).filter((key) => key != null),
  );
  if (keys.length === 0) throw new Error("No devices selected");
  const targets = await Device.retrieveTargets(client, keys, "analogOutput");
  PlatformDevice.checkFound(keys, targets);
  for (const dev of targets) {
    PlatformDevice.checkConfigured(dev);
    const commanded = config.channels.filter(
      (c): c is CommandedChannel => isCommanded(c) && c.device === dev.key,
    );
    if (commanded.length > 0) await configureDevice(client, dev, commanded);
  }
  config.channels = config.channels.map((c) => {
    if (isGenerated(c)) return c;
    const dev = targets.find(({ key }) => key === c.device);
    const pair = dev?.channels.channels[c.port.toString()];
    if (pair == null) return c;
    return { ...c, cmdChannel: pair.command, stateChannel: pair.state };
  });
  return [config, targets[0].rack];
};

export const AnalogWrite = Task.wrapForm({
  Properties,
  Form,
  schemas: ANALOG_WRITE_SCHEMAS,
  deployConfigZ: deployAnalogWriteConfigZ,
  type: "ni_analog_write",
  onConfigure,
  useRedeployTooltip: ICD.useDeviceRedeployTooltip,
});
