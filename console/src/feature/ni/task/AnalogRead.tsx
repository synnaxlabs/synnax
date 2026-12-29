// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { FC } from "react";

import { Device } from "@/feature/ni/device";
import { AIChannelForm } from "@/feature/ni/task/AIChannelForm";
import { Channel } from "@/feature/ni/task/channel";
import { analogReadHardwareZ } from "@/feature/ni/task/checks";
import { configureRead } from "@/feature/ni/task/configureRead";
import { DetailsTitle as Title } from "@/feature/ni/task/DetailsTitle";
import { getAIChannelDeviceKey } from "@/feature/ni/task/getAIChannelDeviceKey";
import { ANALOG_INPUT, holdState } from "@/feature/ni/task/ports";
import { PortsView } from "@/feature/ni/task/PortsView";
import {
  AI_CHANNEL_TYPE_ICONS,
  AI_CHANNEL_TYPE_NAMES,
  type AIChannel,
  ANALOG_READ_SCHEMAS,
  type analogReadConfigZ,
  type AnalogReadSchemas,
  channelPort,
  deployAnalogReadConfigZ,
} from "@/feature/ni/task/types";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<AnalogReadSchemas>>();

// Each device has its own ports.
const portOf = (c: AIChannel): string => `${c.device}/${getAIChannelDeviceKey(c)}`;

const Properties = () => (
  <>
    <Task.Fields.SampleRate />
    <Flex.Box x grow>
      <Task.Fields.StreamRate />
    </Flex.Box>
  </>
);

// What the port cell shows for a channel type that reads from no port. Two characters,
// matching the column's own width.
const NO_PORT = "NA";

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = root.config.channels[itemKey];
  const value = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const { type, channel } = value;
  const skipped = Task.useSkipped(root.config.channels, itemKey, portOf);
  const Icon = AI_CHANNEL_TYPE_ICONS[type];
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      port={channelPort(value) ?? NO_PORT}
      path={entry}
      channel={channel}
      defaultName={device == null ? undefined : ANALOG_INPUT.name(value, device)}
      skipped={skipped}
      icon={{ icon: <Icon />, name: AI_CHANNEL_TYPE_NAMES[type] }}
      portMaxChars={2}
    />
  );
};

const ChannelDetails = ({ path }: Task.Views.DetailsProps<AIChannel>) => {
  const type = PForm.useFieldValue(path.type);
  return <AIChannelForm type={type} path={path} channelsPath={root.config.channels} />;
};

const listItem = Component.renderProp(ChannelListItem);

const channelDetails = Component.renderProp(ChannelDetails);

const DetailsTitle = ({ path }: Task.Views.DetailsProps<AIChannel>) => {
  const value = PForm.useFieldValue(path);
  const channels = PForm.useFieldValue(root.config.channels);
  const device = useChannelDevice(path);
  const hardware = device?.hardware;
  const Icon = AI_CHANNEL_TYPE_ICONS[value.type];
  const port = channelPort(value);
  const own = channels.filter((c) => c.device === value.device);
  const skipped = Task.useSkipped(root.config.channels, value.key, portOf);
  return (
    <Title
      port={
        port == null
          ? null
          : {
              label: String(port),
              state: holdState(ANALOG_INPUT, own, value, hardware),
              disabled: value.disabled,
            }
      }
      type={{ icon: <Icon />, name: AI_CHANNEL_TYPE_NAMES[value.type] }}
      name={{
        channel: value.channel,
        path: path.name,
        defaultName: device == null ? undefined : ANALOG_INPUT.name(value, device),
      }}
      skipped={skipped}
      model={device?.model}
    />
  );
};

const detailsTitle = Component.renderProp(DetailsTitle);

const deviceOf = (c: AIChannel) => c.device;

const hasPortList = (devices: Device.View[]): boolean =>
  devices.some(({ hardware }) => hardware != null);

const Form: FC = () => {
  const devices = Device.useTargets(
    Task.useChannelDeviceKeys(root.config.channels),
    "analogInput",
  );
  PForm.useCheck(root.config, analogReadHardwareZ(devices ?? []));
  const resolve = (ch: AIChannel) => {
    const dev = devices?.find(({ key }) => key === ch.device);
    if (dev == null) return null;
    return {
      channel: dev.channels.channels[getAIChannelDeviceKey(ch)] ?? 0,
    };
  };
  const ports =
    devices != null && hasPortList(devices)
      ? (props: Task.Views.PortsProps<AIChannel>) => (
          <PortsView<AIChannel>
            {...props}
            kind={ANALOG_INPUT}
            devices={devices}
            deviceOf={deviceOf}
            create={(channels, device, port) =>
              // A channel on a port never copies one with no port, such as the built-in
              // sensor.
              Channel.createNextAI(
                channels.filter((c) => "port" in c),
                { device, port },
                devices,
              )
            }
            rack={devices[0].rack}
          />
        )
      : undefined;
  return (
    <Task.Views.ListAndDetails<AIChannel>
      path={root.config.channels}
      listItem={listItem}
      details={channelDetails}
      detailsTitle={detailsTitle}
      createChannel={(channels, copy) =>
        Channel.createNextAI(channels, { copy }, devices)
      }
      tareable
      contextMenuItems={Task.readChannelContextMenuItem}
      resolve={resolve}
      ports={ports}
    />
  );
};

const onConfigure: Task.OnConfigure<typeof analogReadConfigZ> = async (
  client,
  config,
) => [
  config,
  await configureRead(client, config, {
    hardwareZ: analogReadHardwareZ,
    kind: "analogInput",
    dataType: "float32",
    keyOf: getAIChannelDeviceKey,
    name: ANALOG_INPUT.name,
  }),
];

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(root.config.channels)), {
    deploysDevice: true,
  });

export const AnalogRead = Task.wrapForm({
  Properties,
  Form,
  schemas: ANALOG_READ_SCHEMAS,
  deployConfigZ: deployAnalogReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "ni_analog_read",
  onConfigure,
  inputs: ({ channels }) => Task.readInputs(channels),
  useRedeployTooltip,
});
