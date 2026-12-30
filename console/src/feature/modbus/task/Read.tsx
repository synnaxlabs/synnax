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
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { DataType, deep, id, primitive } from "@synnaxlabs/x";
import { type FC, useState } from "react";

import { Server } from "@/feature/modbus/server";
import { AddressField } from "@/feature/modbus/task/AddressField";
import { ByteOrderField } from "@/feature/modbus/task/ByteOrder";
import { getOpenReadChannel } from "@/feature/modbus/task/create";
import { DataTypeCell } from "@/feature/modbus/task/DataTypeCell";
import { RegisterField } from "@/feature/modbus/task/Register";
import {
  RegisterMap,
  RegisterMapProvider,
  useOverlaps,
} from "@/feature/modbus/task/RegisterMap";
import {
  deployReadConfigZ,
  isStringReadChannel,
  isVariableDensityReadChannel,
  READ_CHANNEL_SCHEMAS,
  READ_SCHEMAS,
  type ReadChannel,
  readChannelName,
  type ReadSchemas,
  UNSUPPORTED_DATA_TYPES,
} from "@/feature/modbus/task/types";
import { Scale } from "@/platform/scale";
import { Task } from "@/platform/task";

const path = deep.path<Task.Values<ReadSchemas>>();

const Properties = () => (
  <>
    <Server.Select />
    <Flex.Box x grow wrap>
      <Task.Fields.SampleRate />
      <Task.Fields.StreamRate />
      <Task.FolderField />
    </Flex.Box>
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
  { name: "Scale", width: "22rem", field: true },
];

const ChannelListItem = ({ itemKey, ...rest }: Task.ChannelListItemProps) => {
  const entry = path.config.channels[itemKey];
  const ch = PForm.useFieldValue(entry);
  const dev = Server.useFromConfig();
  const overlapping = useOverlaps(path.config.channels, itemKey);
  const [scaling, setScaling] = useState(false);
  const scalable = isVariableDensityReadChannel(ch)
    ? deep.variant(entry, "type", ch.type)
    : undefined;
  const defaultName = Task.usePlannedChannelName(
    entry.channel,
    dev == null
      ? undefined
      : primitive.isNonZero(ch.name)
        ? ch.name
        : readChannelName(channel.escapeInvalidName(dev.name), ch),
  );
  const item = (
    <Task.Views.ListChannelItem
      {...rest}
      itemKey={itemKey}
      path={entry}
      channel={ch.channel}
      defaultName={defaultName}
      skipped={ch.disabled}
      selectable
    >
      <List.Cell>
        <RegisterField path={entry} schemas={READ_CHANNEL_SCHEMAS} />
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
        {isVariableDensityReadChannel(ch) && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={ch.dataType}
          />
        )}
        {isStringReadChannel(ch) && (
          <ByteOrderField
            path={deep.variant(entry, "type", ch.type)}
            dataType={DataType.STRING.toString()}
          />
        )}
      </List.Cell>
      <List.Cell>
        {scalable != null && (
          <Scale.Toggle
            path={scalable.scale}
            open={scaling}
            onOpenChange={setScaling}
          />
        )}
      </List.Cell>
    </Task.Views.ListChannelItem>
  );
  return (
    <>
      {item}
      {scaling && scalable != null && (
        <Scale.Drawer
          path={scalable.scale}
          rawPath={scalable.raw}
          channel={ch.channel}
          defaultName={defaultName ?? ch.name}
          channels={path.config.channels}
          tareable
          skipped={ch.disabled}
        />
      )}
    </>
  );
};

const createMapChannel = (type: ReadChannel["type"], address: number): ReadChannel => ({
  ...READ_CHANNEL_SCHEMAS[type].parse({ type, address }),
  key: id.create(),
});

const listItem = Component.renderProp(ChannelListItem);

const map = ({ selected, onSelect }: Task.Views.PortsProps<ReadChannel>) => (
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
      createChannel={getOpenReadChannel}
      contextMenuItems={Task.readChannelContextMenuItem}
      tareable
      listItem={listItem}
      resolve={null}
      map={map}
      columns={COLUMNS}
      checkable
    />
  </RegisterMapProvider>
);

const useRedeployTooltip = () =>
  Scale.useRedeployTooltip(Scale.keysOf(PForm.useFieldValue(path.config.channels)), {
    deploysDevice: true,
  });

export const Read = Task.wrapForm({
  Properties,
  Form,
  schemas: READ_SCHEMAS,
  deployConfigZ: deployReadConfigZ,
  saveRule: Task.READ_RATES,
  type: "modbus_read",
  useRedeployTooltip,
});
