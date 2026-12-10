// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/mqtt/broker/Select.css";

import { mqtt } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { net } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/mqtt/broker/Connect";
import { use, useMultiple } from "@/feature/mqtt/broker/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No MQTT brokers connected";

const addressLabel = ({ host, port }: net.Address): string =>
  port == null ? host : `${host}:${port}`;

const ListItem = (props: List.ItemRenderProps<mqtt.broker.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<mqtt.broker.Key, mqtt.broker.Broker>(itemKey);
  if (item == null) return null;
  const { name, address, status } = item;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("mqtt-broker-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("mqtt-broker-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Location.Location value={addressLabel(address)} format={NETWORK.location} />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

// Matches the height of an item in Select.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("mqtt-broker-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = mqtt.broker.brokerZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "MQTT broker",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    mqtt.broker.RetrieveRequest,
    mqtt.broker.Broker,
    mqtt.broker.RetrieveSingleParams
  >((client) => client.mqtt.brokers, {
    name: "MQTT brokers",
    query: BASE_QUERY,
    itemQuery: (key: mqtt.broker.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <LSelect.Single<mqtt.broker.Key, mqtt.broker.Broker | undefined>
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

// A broker holds its whole connection, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.mqtt.brokers.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
  };
};

const Any = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

const NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: SOURCE.retrieve,
  Any,
};

/** @returns what a task form with no broker offers. */
const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: NETWORK.make,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the MQTT broker of a task form. */
export const Select = () => {
  const openConnect = useConnectModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onConfigure={(key) => void openConnect({ deviceKey: key })}
      emptyContent={EMPTY_CONTENT}
      label="MQTT broker"
      make={NETWORK.make}
      icon={NETWORK.icon}
      connect={connect}
    />
  );
};

const useBroker = (query: { key: mqtt.broker.Key }) => ({
  ...use(query),
  configured: true,
});

/**
 * Wraps the body of a task form that renders against the MQTT broker of the task.
 * Until the task has a broker, the wrapper offers to select or connect one.
 */
export const wrapTaskForm = (
  Content: FC<Device.TaskFormContentProps<mqtt.broker.Broker>>,
): FC<{}> =>
  Device.wrapTaskForm({
    use: useBroker,
    resourceID: mqtt.broker.resourceID,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
