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
import { digitalOutputName, digitalOutputStateName } from "@/feature/ni/task/ports";
import { LinesView } from "@/feature/ni/task/PortsView";
import {
  deployDigitalWriteConfigZ,
  DIGITAL_WRITE_SCHEMAS,
  type digitalWriteConfigZ,
  type DigitalWriteSchemas,
  type DOChannel,
} from "@/feature/ni/task/types";
import { usePlannedName } from "@/feature/ni/task/usePlannedName";
import { useChannelDevice } from "@/feature/ni/task/usePort";
import { Task } from "@/platform/task";

const root = deep.path<Task.Values<DigitalWriteSchemas>>();

const Properties = () => (
  <Flex.Box x>
    <Task.Fields.ExecutionRate />
    <Task.Fields.StateUpdateRate />
    <Task.FolderField />
  </Flex.Box>
);

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = root.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const device = useChannelDevice(entry);
  const defaultName = usePlannedName(
    entry.cmdChannel,
    device == null ? undefined : digitalOutputName(ch, device),
  );
  const stateDefaultName = usePlannedName(
    entry.stateChannel,
    device == null ? undefined : digitalOutputStateName(ch, device),
  );
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.cmdChannel}
      defaultName={defaultName}
      stateChannel={ch.stateChannel}
      stateDefaultName={stateDefaultName}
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
  PForm.useCheck(root.config, digitalHardwareZ(devices ?? [], "output"));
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
      resolve={null}
      map={map}
    />
  );
};

const checkDevice = (client: Synnax, config: z.infer<typeof digitalWriteConfigZ>) =>
  checkDevices(client, config, (devices) => digitalHardwareZ(devices, "output"));

export const DigitalWrite = Task.wrapForm({
  Properties,
  Form,
  schemas: DIGITAL_WRITE_SCHEMAS,
  deployConfigZ: deployDigitalWriteConfigZ,
  checkDevice,
  type: "ni_digital_write",
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
