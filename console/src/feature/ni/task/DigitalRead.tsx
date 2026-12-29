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
import { digitalHardwareZ } from "@/feature/ni/task/checks";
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
import { usePlannedName } from "@/feature/ni/task/usePlannedName";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<DigitalReadSchemas>>();

const Properties = () => (
  <Flex.Box x wrap>
    <Task.Fields.SampleRate />
    <Task.Fields.StreamRate />
    <Task.FolderField />
  </Flex.Box>
);

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = root.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const defaultName = usePlannedName(
    entry.channel,
    device == null ? undefined : digitalInputName(ch, device),
  );
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={defaultName}
      skipped={ch.disabled}
      selectable
    >
      <LineCells path={entry} />
    </Task.Views.ListChannelItem>
  );
};

const listItem = Component.renderProp(ChannelListItem);

const Form: FC = () => {
  const devices = Device.useViews(Task.useChannelDeviceKeys(root.config.channels));
  PForm.useCheck(root.config, digitalHardwareZ(devices ?? [], "input"));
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
      resolve={null}
      map={map}
    />
  );
};

const checkDevice = (client: Synnax, config: z.infer<typeof digitalReadConfigZ>) =>
  checkDevices(client, config, (devices) => digitalHardwareZ(devices, "input"));

export const DigitalRead = Task.wrapForm({
  Properties,
  Form,
  schemas: DIGITAL_READ_SCHEMAS,
  deployConfigZ: deployDigitalReadConfigZ,
  checkDevice,
  type: "ni_digital_read",
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
