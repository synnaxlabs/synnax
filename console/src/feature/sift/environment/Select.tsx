// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/sift/environment/Select.css";

import { sift } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Location, Status } from "@synnaxlabs/pluto";
import type { net } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/sift/environment/Connect";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No Sift environments";

const addressLabel = ({ host, port }: net.Address): string =>
  port == null ? host : `${host}:${port}`;

const ListItem = (props: List.ItemRenderProps<sift.environment.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<sift.environment.Key, sift.environment.Environment>(
    itemKey,
  );
  if (item == null) return null;
  const { name, address, status } = item;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("sift-environment-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("sift-environment-select", "item-text")}>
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

const DIALOG_PROPS = { className: CSS.BE("sift-environment-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = sift.environment.environmentZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "Sift environment",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    sift.environment.RetrieveRequest,
    sift.environment.Environment,
    sift.environment.RetrieveSingleParams
  >((client) => client.sift.environments, {
    name: "Sift environments",
    query: BASE_QUERY,
    itemQuery: (key: sift.environment.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <LSelect.Single<sift.environment.Key, sift.environment.Environment | undefined>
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

// An environment holds its whole connection, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.sift.environments.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: sift.environment.TYPE_RESOURCE_ID,
  };
};

export interface SelectProps extends Pick<Device.SelectProps, "onChange"> {}

/** Selects the Sift environment of a form. */
export const Select = ({ onChange }: SelectProps) => {
  const openConnect = useConnectModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onChange={onChange}
      onConfigure={(key) => void openConnect({ deviceKey: key })}
      emptyContent={EMPTY_CONTENT}
      label="Sift environment"
      resourceName="environment"
      make={NETWORK.make}
      icon={NETWORK.icon}
      connect={connect}
    />
  );
};
