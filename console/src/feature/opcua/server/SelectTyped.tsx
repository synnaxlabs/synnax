// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/server/SelectTyped.css";

import { opcua } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK } from "@/feature/opcua/server/Connect";
import { useMultiple } from "@/feature/opcua/server/queries";
import { CSS } from "@/platform/css";
import type { Device } from "@/platform/device";

const ListItem = (props: List.ItemRenderProps<opcua.server.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<opcua.server.Key, opcua.server.Server>(itemKey);
  if (item == null) return null;
  const { name, connection, status } = item;
  return (
    <Select.Item
      {...props}
      className={CSS.BE("opcua-server-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("opcua-server-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Location.Location value={connection.endpoint} format={NETWORK.location} />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </Select.Item>
  );
};

const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("opcua-server-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = opcua.server.serverZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "OPC UA server",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    opcua.server.RetrieveRequest,
    opcua.server.Server,
    opcua.server.RetrieveSingleParams
  >((client) => client.opcua.servers, {
    name: "OPC UA servers",
    query: BASE_QUERY,
    itemQuery: (key: opcua.server.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Select.Single<opcua.server.Key, opcua.server.Server | undefined>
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
 * Lists and reads OPC UA servers from the typed server table. A server holds its whole
 * connection, so it is always configured.
 */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.opcua.servers.retrieve({ key });
    return { rack, configured: true };
  },
};

const TypedAny = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

/** Reads the typed OPC UA servers for a task form with no server. */
export const TYPED_NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: TYPED_SOURCE.retrieve,
  Any: TypedAny,
};
