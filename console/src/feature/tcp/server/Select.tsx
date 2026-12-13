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
import { Location } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/tcp/server/Connect";
import { use, useMultiple } from "@/feature/tcp/server/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No TCP devices connected";

const SelectList = Device.createTypedList<
  tcp.server.RetrieveRequest,
  tcp.server.Server,
  tcp.server.RetrieveSingleParams
>({
  source: (client) => client.tcp.servers,
  name: "TCP servers",
  resourceName: "TCP device",
  schema: tcp.server.serverZ,
  block: "tcp-server-select",
  detail: ({ address }) => (
    <Location.Location
      value={Device.formatAddress(address.host, address.port)}
      format={NETWORK.location}
    />
  ),
});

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
