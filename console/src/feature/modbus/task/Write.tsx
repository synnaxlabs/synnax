// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/task/Task.css";

import { channel } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { DataType, deep, id, primitive } from "@synnaxlabs/x";
import type { FC } from "react";

import { Server } from "@/feature/modbus/server";
import { AddressField } from "@/feature/modbus/task/AddressField";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenWriteChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
import { RegisterField } from "@/feature/modbus/task/Register";
import {
  RegisterMap,
  RegisterMapProvider,
  useOverlaps,
} from "@/feature/modbus/task/RegisterMap";
import {
  deployWriteConfigZ,
  UNSUPPORTED_DATA_TYPES,
  WRITE_CHANNEL_SCHEMAS,
  WRITE_SCHEMAS,
  type WriteChannel,
  type WriteChannelType,
  type WriteSchemas,
} from "@/feature/modbus/task/types";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<WriteSchemas>>();

const Properties = () => (
  <>
    <Server.Select />
    <Task.FolderField />
  </>
);

const COLUMNS: List.Column[] = [
  { name: "Type", width: "30rem", field: true },
  { name: "Address", width: "24rem", field: true },
  { name: "Data type", width: "26rem", field: true },
  {
    name: "Byte order",
    width: "var(--console-modbus-byte-order-width, 27rem)",
    field: true,
  },
];

// Auto-generated channel names keep the released type spellings, so channels created
// before the labels were renamed keep matching.
const NAME_TYPES: Record<WriteChannelType, string> = {
  coil: "coil_output",
  holding_register: "holding_register_output",
  holding_register_bit: "holding_register_bit_output",
};

const commandName = (deviceName: string, channel: WriteChannel) => {
  let s = `${deviceName}_${NAME_TYPES[channel.type]}_${channel.address}`;
  if (channel.type === "holding_register")
    s += `_${new DataType(channel.dataType).toString(true)}`;
  if (channel.type === "holding_register_bit") s += `_${channel.bit}`;
  return `${s}_cmd`;
};

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const dev = Server.useFromConfig();
  const overlapping = useOverlaps(path.config.channels, itemKey);
  const defaultName = Task.usePlannedChannelName(
    entry.channel,
    dev == null
      ? undefined
      : primitive.isNonZero(ch.name)
        ? ch.name
        : commandName(channel.escapeInvalidName(dev.name), ch),
  );
  return (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      cmdPath={entry.channel}
      channel={ch.channel}
      defaultName={defaultName}
      skipped={ch.disabled}
      selectable
    >
      <List.Cell>
        <RegisterField path={entry} schemas={WRITE_CHANNEL_SCHEMAS} />
      </List.Cell>
      <List.Cell>
        <AddressField path={entry} variant="shadow" overlapping={overlapping} />
      </List.Cell>
      <List.Cell>
        <DataTypeCell
          path={entry}
          channel={ch}
          hideDataTypes={UNSUPPORTED_DATA_TYPES}
        />
      </List.Cell>
      <List.Cell>
        {ch.type === "holding_register" && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={ch.dataType}
          />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
};

const createMapChannel = (type: WriteChannelType, address: number): WriteChannel => ({
  ...WRITE_CHANNEL_SCHEMAS[type].parse({ type, address }),
  key: id.create(),
});

const listItem = Component.renderProp(ChannelListItem);

const map = ({ selected, onSelect }: Task.Views.PortsProps<WriteChannel>) => (
  <RegisterMap
    path={path.config.channels}
    createChannel={createMapChannel}
    selected={selected}
    onSelect={onSelect}
  />
);

const Form: FC = () => (
  <RegisterMapProvider>
    <Task.Views.List
      path={path.config.channels}
      createChannel={getOpenWriteChannel}
      contextMenuItems={Task.readChannelContextMenuItem}
      listItem={listItem}
      resolve={null}
      map={map}
      columns={COLUMNS}
      checkable
    />
  </RegisterMapProvider>
);

export const Write = Task.wrapForm({
  Properties,
  Form,
  schemas: WRITE_SCHEMAS,
  deployConfigZ: deployWriteConfigZ,
  type: "modbus_write",
  useRedeployTooltip: Task.useDeviceRedeployTooltip,
});
