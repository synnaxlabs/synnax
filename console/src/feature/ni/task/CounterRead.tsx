// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import { Device } from "@/feature/ni/device";
import { Channel } from "@/feature/ni/task/channel";
import { checkDevices } from "@/feature/ni/task/checkDevices";
import { counterReadHardwareZ } from "@/feature/ni/task/checks";
import { CIChannelForm } from "@/feature/ni/task/CIChannelForm";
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
import { usePlannedName } from "@/feature/ni/task/usePlannedName";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<CounterReadSchemas>>();

const Properties = () => (
  <>
    <Task.Fields.SampleRate />
    <Flex.Box x grow>
      <Task.Fields.StreamRate />
      <Task.FolderField />
    </Flex.Box>
  </>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const { itemKey } = props;
  const entry = root.config.channels[itemKey];
  const value = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const { port, type, channel } = value;
  const defaultName = usePlannedName(
    entry.channel,
    device == null ? undefined : COUNTER_INPUT.name(value, device),
  );
  const Icon = CI_CHANNEL_TYPE_ICONS[type];
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      port={port}
      path={entry}
      channel={channel}
      defaultName={defaultName}
      skipped={value.disabled}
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
  const defaultName = usePlannedName(
    path.channel,
    device == null ? undefined : COUNTER_INPUT.name(value, device),
  );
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
        defaultName,
      }}
      skipped={value.disabled}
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
  const devices = Device.useViews(Task.useChannelDeviceKeys(root.config.channels));
  PForm.useCheck(root.config, counterReadHardwareZ(devices ?? []));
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
      resolve={null}
      ports={ports}
    />
  );
};

const checkDevice = (client: Synnax, config: z.infer<typeof counterReadConfigZ>) =>
  checkDevices(client, config, counterReadHardwareZ);

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(root.config.channels)), {
    deploysDevice: true,
  });

export const CounterRead = Task.wrapForm({
  Properties,
  Form,
  schemas: COUNTER_READ_SCHEMAS,
  deployConfigZ: deployCounterReadConfigZ,
  type: "ni_counter_read",
  checkDevice,
  useRedeployTooltip,
});
