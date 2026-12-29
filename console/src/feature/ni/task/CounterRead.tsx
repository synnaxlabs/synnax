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
import { Channel } from "@/feature/ni/task/channel";
import { counterReadHardwareZ } from "@/feature/ni/task/checks";
import { CIChannelForm } from "@/feature/ni/task/CIChannelForm";
import { configureRead } from "@/feature/ni/task/configureRead";
import { DetailsTitle as Title } from "@/feature/ni/task/DetailsTitle";
import { COUNTER_INPUT, holdState } from "@/feature/ni/task/ports";
import { PortsView } from "@/feature/ni/task/PortsView";
import {
  CI_CHANNEL_TYPE_ICONS,
  CI_CHANNEL_TYPE_NAMES,
  type CIChannel,
  COUNTER_READ_SCHEMAS,
  type counterReadConfigZ,
  type CounterReadSchemas,
  deployCounterReadConfigZ,
} from "@/feature/ni/task/types";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<CounterReadSchemas>>();

// Each device has its own ports.
const portOf = (c: CIChannel): string => `${c.device}/${c.port}`;

const Properties = () => (
  <>
    <Task.Fields.SampleRate />
    <Flex.Box x grow>
      <Task.Fields.StreamRate />
    </Flex.Box>
  </>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = root.config.channels[itemKey];
  const value = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const { port, type, channel } = value;
  const skipped = Task.useSkipped(root.config.channels, itemKey, portOf);
  const Icon = CI_CHANNEL_TYPE_ICONS[type];
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      port={port}
      path={entry}
      channel={channel}
      defaultName={device == null ? undefined : COUNTER_INPUT.name(value, device)}
      skipped={skipped}
      icon={{ icon: <Icon />, name: CI_CHANNEL_TYPE_NAMES[type] }}
      portMaxChars={2}
    />
  );
};

const ChannelDetails = ({ path }: Task.Views.DetailsProps<CIChannel>) => {
  const type = PForm.useFieldValue(path.type);
  return <CIChannelForm type={type} path={path} channelsPath={root.config.channels} />;
};

const channelDetails = Component.renderProp(ChannelDetails);

const DetailsTitle = ({ path }: Task.Views.DetailsProps<CIChannel>) => {
  const value = PForm.useFieldValue(path);
  const channels = PForm.useFieldValue(root.config.channels);
  const device = useChannelDevice(path);
  const Icon = CI_CHANNEL_TYPE_ICONS[value.type];
  const own = channels.filter((c) => c.device === value.device);
  const skipped = Task.useSkipped(root.config.channels, value.key, portOf);
  return (
    <Title
      port={{
        label: String(value.port),
        state: holdState(COUNTER_INPUT, own, value),
        disabled: value.disabled,
      }}
      type={{ icon: <Icon />, name: CI_CHANNEL_TYPE_NAMES[value.type] }}
      name={{
        channel: value.channel,
        path: path.name,
        defaultName: device == null ? undefined : COUNTER_INPUT.name(value, device),
      }}
      skipped={skipped}
      model={device?.model}
    />
  );
};

const detailsTitle = Component.renderProp(DetailsTitle);

const listItem = Component.renderProp(ChannelListItem);

const deviceOf = (c: CIChannel) => c.device;

const hasPortList = (devices: Device.View[]): boolean =>
  devices.some(({ hardware }) => hardware != null);

const Form: FC = () => {
  const devices = Device.useTargets(
    Task.useChannelDeviceKeys(root.config.channels),
    "counterInput",
  );
  PForm.useCheck(root.config, counterReadHardwareZ(devices ?? []));
  const resolve = (ch: CIChannel) => {
    const dev = devices?.find(({ key }) => key === ch.device);
    if (dev == null) return null;
    return { channel: dev.channels.channels[ch.port.toString()] ?? 0 };
  };
  const ports =
    devices != null && hasPortList(devices)
      ? (props: Task.Views.PortsProps<CIChannel>) => (
          <PortsView<CIChannel>
            {...props}
            kind={COUNTER_INPUT}
            devices={devices}
            deviceOf={deviceOf}
            create={(channels, device, port) =>
              Channel.createNextCI(channels, { device, port }, devices)
            }
            rack={devices[0].rack}
          />
        )
      : undefined;
  return (
    <Task.Views.ListAndDetails<CIChannel>
      path={root.config.channels}
      listItem={listItem}
      details={channelDetails}
      detailsTitle={detailsTitle}
      createChannel={(channels, copy) =>
        Channel.createNextCI(channels, { copy }, devices)
      }
      tareable
      contextMenuItems={Task.readChannelContextMenuItem}
      resolve={resolve}
      ports={ports}
    />
  );
};

const onConfigure: Task.OnConfigure<typeof counterReadConfigZ> = async (
  client,
  config,
) => [
  config,
  await configureRead(client, config, {
    hardwareZ: counterReadHardwareZ,
    kind: "counterInput",
    dataType: "float64",
    keyOf: (c) => c.port.toString(),
    name: COUNTER_INPUT.name,
  }),
];

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(root.config.channels)), {
    deploysDevice: true,
  });

export const CounterRead = Task.wrapForm({
  Properties,
  Form,
  schemas: COUNTER_READ_SCHEMAS,
  deployConfigZ: deployCounterReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "ni_counter_read",
  onConfigure,
  inputs: ({ channels }) => Task.readInputs(channels),
  useRedeployTooltip,
});
