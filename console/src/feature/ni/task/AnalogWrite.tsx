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
import { AOChannelForm } from "@/feature/ni/task/AOChannelForm";
import { Channel } from "@/feature/ni/task/channel";
import { checkDevices } from "@/feature/ni/task/checkDevices";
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
import { usePlannedName } from "@/feature/ni/task/usePlannedName";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<AnalogWriteSchemas>>();

const contextMenuItems = (props: Task.ContextMenuItemProps<AOChannel>) => {
  const channel = props.channels.find(({ key }) => key === props.keys[0]);
  if (channel == null || isGenerated(channel)) return null;
  return Task.writeChannelContextMenuItems(props);
};

const Properties = () => (
  <Flex.Box x>
    <Task.Fields.ExecutionRate />
    <Task.Fields.StateUpdateRate />
    <Task.FolderField />
  </Flex.Box>
);

const ChannelListItem = (props: Task.ChannelListItemProps) => {
  const entry = root.config.channels[props.itemKey];
  const item = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const commanded = deep.variant(entry, "type", "ao_voltage");
  const named = item == null || isGenerated(item) || device == null ? null : item;
  const defaultName = usePlannedName(
    commanded.cmdChannel,
    named == null || device == null ? undefined : ANALOG_OUTPUT.name(named, device),
  );
  const stateDefaultName = usePlannedName(
    commanded.stateChannel,
    named == null || device == null ? undefined : analogOutputStateName(named, device),
  );
  if (item == null) return null;
  const Icon = AO_CHANNEL_TYPE_ICONS[item.type];
  return (
    <Task.Views.ListAndDetailsChannelItem
      {...props}
      {...(!isGenerated(item) && {
        channel: item.cmdChannel,
        defaultName,
        stateChannel: item.stateChannel,
        stateDefaultName,
      })}
      port={item.port}
      skipped={item.disabled}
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
  const defaultName = usePlannedName(
    deep.variant(path, "type", "ao_voltage").cmdChannel,
    device == null ? undefined : ANALOG_OUTPUT.name(value, device),
  );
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
              defaultName,
            }
      }
      skipped={value.disabled}
      model={device?.model}
    />
  );
};

const detailsTitle = Component.renderProp(DetailsTitle);
const channelListItem = Component.renderProp(ChannelListItem);

const deviceOf = (c: AOChannel) => c.device;

const Form: FC = () => {
  const devices = Device.useViews(Task.useChannelDeviceKeys(root.config.channels));
  PForm.useCheck(root.config, analogWriteHardwareZ(devices ?? []));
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
      resolve={null}
      ports={ports}
    />
  );
};

const checkDevice = (client: Synnax, config: z.infer<typeof analogWriteConfigZ>) =>
  checkDevices(client, config, analogWriteHardwareZ);

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(root.config.channels)), {
    deploysDevice: true,
  });

export const AnalogWrite = Task.wrapForm({
  Properties,
  Form,
  schemas: ANALOG_WRITE_SCHEMAS,
  deployConfigZ: deployAnalogWriteConfigZ,
  type: "ni_analog_write",
  checkDevice,
  useRedeployTooltip,
});
