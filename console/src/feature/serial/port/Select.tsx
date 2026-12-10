// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/serial/port/Select.css";

import { serial } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/serial/port/Connect";
import { use, useMultiple } from "@/feature/serial/port/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No serial devices connected";

const ListItem = (props: List.ItemRenderProps<serial.port.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<serial.port.Key, serial.port.Port>(itemKey);
  if (item == null) return null;
  const { name, path, status } = item;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("serial-port-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("serial-port-select", "item-text")}>
        <Text.Text
          el="span"
          overflow="fade"
          className={CSS.BE("serial-port-select", "item-name")}
        >
          {name}
        </Text.Text>
        <Location.Location
          value={path}
          format={NETWORK.location}
          className={CSS.BE("serial-port-select", "item-location")}
        />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("serial-port-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = serial.port.portZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "device",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    serial.port.RetrieveRequest,
    serial.port.Port,
    serial.port.RetrieveSingleParams
  >((client) => client.serial.ports, {
    name: "Serial ports",
    query: BASE_QUERY,
    itemQuery: (key: serial.port.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <LSelect.Single<serial.port.Key, serial.port.Port | undefined>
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

// A port holds its path and line, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.serial.ports.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: serial.port.TYPE_RESOURCE_ID,
  };
};

const Any = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

const NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: SOURCE.retrieve,
  Any,
};

/** @returns what a task form with no serial port offers. */
export const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: NETWORK.make,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the serial port of a task form. */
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

/** The serial port with the key, which a task form can always render against. */
export const useConfigured = (query: { key: serial.port.Key }) => ({
  ...use(query),
  configured: true,
});
