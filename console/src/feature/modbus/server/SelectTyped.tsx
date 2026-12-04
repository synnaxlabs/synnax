// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/server/SelectTyped.css";

import { modbus } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK } from "@/feature/modbus/server/Connect";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const DEFAULT_PORT = 502;

// Where the Driver reaches the server: its address, or its serial port.
const locationOf = (connection: modbus.server.Connection): string =>
  connection.transport === "rtu"
    ? connection.serialPort
    : Device.formatAddress(
        connection.address.host,
        connection.address.port ?? DEFAULT_PORT,
      );

const ListItem = (props: List.ItemRenderProps<modbus.server.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<modbus.server.Key, modbus.server.Server>(itemKey);
  if (item == null) return null;
  const { name, connection, status } = item;
  return (
    <Select.Item
      {...props}
      className={CSS.BE("modbus-server-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("modbus-server-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Location.Location value={locationOf(connection)} format={NETWORK.location} />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </Select.Item>
  );
};

const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("modbus-server-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = modbus.server.serverZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "Modbus server",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    modbus.server.RetrieveRequest,
    modbus.server.Server,
    modbus.server.RetrieveSingleParams
  >((client) => client.modbus.servers, {
    name: "Modbus servers",
    query: BASE_QUERY,
    itemQuery: (key: modbus.server.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Select.Single<modbus.server.Key, modbus.server.Server | undefined>
      {...rest}
      resourceName={resourceName}
      value={value}
      onChange={onChange}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
      onSearch={search}
      status={status}
      itemHeight={ITEM_HEIGHT}
      dialogProps={DIALOG_PROPS}
      triggerProps={{ renderEndContent: renderStatus, ...triggerProps }}
    >
      {({ key, ...p }) => <ListItem key={key} {...p} />}
    </Select.Single>
  );
};

/**
 * Lists and reads Modbus servers from the typed server table. A server holds its whole
 * connection, so it is always configured.
 */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.modbus.servers.retrieve({ key });
    return { rack, configured: true };
  },
};
