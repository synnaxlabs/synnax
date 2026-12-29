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
import { digitalHardwareZ } from "@/feature/ni/task/checks";
import { configureRead } from "@/feature/ni/task/configureRead";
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
      createChannel={(channels, copy) =>
        Channel.createNextDI(channels, { copy }, devices)
      }
      listItem={listItem}
      columns={LINE_COLUMNS}
      checkable
      contextMenuItems={Task.readChannelContextMenuItem}
      resolve={resolve}
      map={map}
    />
  );
};

const onConfigure: Task.OnConfigure<typeof digitalReadConfigZ> = async (
  client,
  config,
) => [
  config,
  await configureRead(client, config, {
    hardwareZ: (devices) => digitalHardwareZ(devices, "input"),
    kind: "digitalInput",
    dataType: "uint8",
    keyOf: getDigitalChannelDeviceKey,
    name: digitalInputName,
  }),
];

export const DigitalRead = Task.wrapForm({
  Properties,
  Form,
  schemas: DIGITAL_READ_SCHEMAS,
  deployConfigZ: deployDigitalReadConfigZ,
  saveRule: Task.READ_RATES,
  onConfigure,
  type: "ni_digital_read",
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
