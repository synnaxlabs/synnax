// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/kafka/cluster/Select.css";

import { kafka } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";
import type { net } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/kafka/cluster/Connect";
import { use, useMultiple } from "@/feature/kafka/cluster/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No Kafka clusters connected";

const brokerLabel = ({ host, port }: net.Address): string =>
  port == null ? host : `${host}:${port}`;

const SelectList = Device.createTypedList<
  kafka.cluster.RetrieveRequest,
  kafka.cluster.Cluster,
  kafka.cluster.RetrieveSingleParams
>({
  source: (client) => client.kafka.clusters,
  name: "Kafka clusters",
  resourceName: "Kafka cluster",
  schema: kafka.cluster.clusterZ,
  block: "kafka-cluster-select",
  detail: ({ brokers }) => (
    <Location.Location
      value={brokers.map(brokerLabel).join(", ")}
      format={NETWORK.location}
    />
  ),
});

// A cluster holds its whole connection, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.kafka.clusters.retrieve({ key });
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

/** @returns what a task form with no cluster offers. */
const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: NETWORK.make,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the Kafka cluster of a task form. */
export const Select = () => {
  const openConnect = useConnectModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onConfigure={(key) => void openConnect({ deviceKey: key })}
      emptyContent={EMPTY_CONTENT}
      label="Kafka cluster"
      make={NETWORK.make}
      icon={NETWORK.icon}
      connect={connect}
    />
  );
};

const useCluster = (query: { key: kafka.cluster.Key }) => ({
  ...use(query),
  configured: true,
});

/**
 * Wraps the body of a task form that renders against the Kafka cluster of the task.
 * Until the task has a cluster, the wrapper offers to select or connect one.
 */
export const wrapTaskForm = (
  Content: FC<Device.TaskFormContentProps<kafka.cluster.Cluster>>,
): FC<{}> =>
  Device.wrapTaskForm({
    use: useCluster,
    resourceID: kafka.cluster.resourceID,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
