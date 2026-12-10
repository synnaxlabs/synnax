// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/http/server/Select.css";

import { http } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Status } from "@synnaxlabs/pluto";
import type { FC, ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/http/server/Connect";
import { use, useMultiple } from "@/feature/http/server/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No HTTP servers connected";

const ListItem = (props: List.ItemRenderProps<http.server.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<http.server.Key, http.server.Server>(itemKey);
  if (item == null) return null;
  const { name, address, status } = item;
  return (
    <LSelect.Item {...props} className={CSS.BE("http-server-select", "item")}>
      <Flex.Box y grow className={CSS.BE("http-server-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Text.Text el="span" level="small" color={9} overflow="fade">
          {address.port == null ? address.host : `${address.host}:${address.port}`}
        </Text.Text>
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

const SelectList = Device.createTypedList<
  http.server.RetrieveRequest,
  http.server.Server,
  http.server.RetrieveSingleParams
>({
  source: (client) => client.http.servers,
  name: "HTTP servers",
  resourceName: "HTTP server",
  schema: http.server.serverZ,
  block: "http-server-select",
  Item: ListItem,
});

// A server holds its whole connection, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.http.servers.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: http.server.TYPE_RESOURCE_ID,
  };
};

const Any = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

const NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: SOURCE.retrieve,
  Any,
};

const useNoneSelected = (): Device.NoneSelectedParams => ({
  make: NETWORK.make,
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the HTTP server of a task form. */
export const Select = () => {
  const openConnect = useConnectModal();
  const connect = useConnect();
  return (
    <Device.Select
      source={SOURCE}
      onConfigure={(key) => void openConnect({ deviceKey: key })}
      emptyContent={EMPTY_CONTENT}
      label="HTTP server"
      make={NETWORK.make}
      icon={NETWORK.icon}
      connect={connect}
    />
  );
};

const useServer = (query: { key: http.server.Key }) => ({
  ...use(query),
  configured: true,
});

/**
 * Wraps the body of a task form that renders against the HTTP server of the task. Until
 * the task has a server, the wrapper offers to select or connect one.
 */
export const wrapTaskForm = (
  Content: FC<Device.TaskFormContentProps<http.server.Server>>,
): FC<{}> =>
  Device.wrapTaskForm({
    use: useServer,
    resourceID: http.server.resourceID,
    useConfigure: useConnectModal,
    useNoneSelected,
    Content,
  });
