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
import { Location } from "@synnaxlabs/pluto";
import type { net } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/mqtt/broker/Connect";
import { use, useMultiple } from "@/feature/mqtt/broker/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No MQTT brokers connected";

const addressLabel = ({ host, port }: net.Address): string =>
  port == null ? host : `${host}:${port}`;

const SelectList = Device.createTypedList<
  mqtt.broker.RetrieveRequest,
  mqtt.broker.Broker,
  mqtt.broker.RetrieveSingleParams
>({
  source: (client) => client.mqtt.brokers,
  name: "MQTT brokers",
  resourceName: "MQTT broker",
  schema: mqtt.broker.brokerZ,
  block: "mqtt-broker-select",
  detail: ({ address }) => (
    <Location.Location value={addressLabel(address)} format={NETWORK.location} />
  ),
});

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
