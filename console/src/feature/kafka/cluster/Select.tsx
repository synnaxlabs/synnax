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
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { net } from "@synnaxlabs/x";
import type { FC, ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/kafka/cluster/Connect";
import { use, useMultiple } from "@/feature/kafka/cluster/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No Kafka clusters connected";

const brokerLabel = ({ host, port }: net.Address): string =>
  port == null ? host : `${host}:${port}`;

const ListItem = (props: List.ItemRenderProps<kafka.cluster.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<kafka.cluster.Key, kafka.cluster.Cluster>(itemKey);
  if (item == null) return null;
  const { name, brokers, status } = item;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("kafka-cluster-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("kafka-cluster-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Location.Location
          value={brokers.map(brokerLabel).join(", ")}
          format={NETWORK.location}
        />
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

// Matches the height of an item in Select.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("kafka-cluster-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = kafka.cluster.clusterZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "Kafka cluster",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    kafka.cluster.RetrieveRequest,
    kafka.cluster.Cluster,
    kafka.cluster.RetrieveSingleParams
  >((client) => client.kafka.clusters, {
    name: "Kafka clusters",
    query: BASE_QUERY,
    itemQuery: (key: kafka.cluster.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <LSelect.Single<kafka.cluster.Key, kafka.cluster.Cluster | undefined>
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
    resource: kafka.cluster.TYPE_RESOURCE_ID,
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
    resourceID: kafka.cluster.resourceID,
    use: useCluster,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
