// Copyright 2027 Synnax Labs, Inc.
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
import type { FC } from "react";

import { NETWORK, useConnectModal } from "@/feature/mqtt/broker/Connect";
import { use, useMultiple } from "@/feature/mqtt/broker/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No MQTT brokers connected";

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
    <Location.Location
      value={Device.formatAddress(address.host, address.port)}
      format={NETWORK.location}
    />
  ),
});

// A broker holds its whole connection, so it is always configured.
const SOURCE: Device.SelectSource = {
  typeName: "MQTT broker",
  List: SelectList,
  resourceID: mqtt.broker.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.mqtt.brokers.retrieve({ key });
    return { rack, configured: true };
  },
};

const select = Device.createSelect({
  source: SOURCE,
  integration: NETWORK,
  emptyContent: EMPTY_CONTENT,
  resource: mqtt.broker.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** Selects the MQTT broker of a task form. */
export const { Select } = select;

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
    useNoneSelected: select.useNoneSelected,
    Content,
  });
