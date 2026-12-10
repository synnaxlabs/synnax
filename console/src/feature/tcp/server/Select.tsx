// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/tcp/server/Select.css";

import { tcp } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/tcp/server/Connect";
import { use, useMultiple } from "@/feature/tcp/server/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No TCP devices connected";

const ListItem = (props: List.ItemRenderProps<tcp.server.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<tcp.server.Key, tcp.server.Server>(itemKey);
  if (item == null) return null;
  const { name, address, status } = item;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("tcp-server-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("tcp-server-select", "item-text")}>
        <Text.Text
          el="span"
          overflow="fade"
          className={CSS.BE("tcp-server-select", "item-name")}
        >
          {name}
        </Text.Text>
        <Location.Location
          value={Device.formatAddress(address.host, address.port)}
          format={NETWORK.location}
          className={CSS.BE("tcp-server-select", "item-location")}
        />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("tcp-server-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = tcp.server.serverZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "TCP device",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    tcp.server.RetrieveRequest,
    tcp.server.Server,
    tcp.server.RetrieveSingleParams
  >((client) => client.tcp.servers, {
    name: "TCP servers",
    query: BASE_QUERY,
    itemQuery: (key: tcp.server.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <LSelect.Single<tcp.server.Key, tcp.server.Server | undefined>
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
    </LSelect.Single>
  );
};

// A server holds its whole address, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.tcp.servers.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: tcp.server.TYPE_RESOURCE_ID,
  };
};

const Any = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

const NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: SOURCE.retrieve,
  Any,
};

/** @returns what a task form with no TCP server offers. */
export const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: NETWORK.make,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the TCP server of a task form. */
export const Select = () => {
  const openConnect = useConnectModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onConfigure={(key) => void openConnect({ deviceKey: key })}
      emptyContent={EMPTY_CONTENT}
      label={NETWORK.title}
      make={NETWORK.make}
      icon={NETWORK.icon}
      connect={connect}
    />
  );
};

/** The TCP server with the key, which a task form can always render against. */
export const useConfigured = (query: { key: tcp.server.Key }) => ({
  ...use(query),
  configured: true,
});
