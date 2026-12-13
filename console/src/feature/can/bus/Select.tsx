// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/can/bus/Select.css";

import { can } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK, useConnectModal } from "@/feature/can/bus/Connect";
import { use, useMultiple } from "@/feature/can/bus/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No CAN buses connected";

const SelectList = Device.createTypedList<
  can.bus.RetrieveRequest,
  can.bus.Bus,
  can.bus.RetrieveSingleParams
>({
  source: (client) => client.can.buses,
  name: "CAN buses",
  resourceName: "device",
  schema: can.bus.busZ,
  block: "can-bus-select",
  detail: ({ adapter }) => (
    <Location.Location value={adapter.interface} format={NETWORK.location} />
  ),
});

// A bus holds its interface, so it is always configured.
const SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack } = await client.can.buses.retrieve({ key });
    return { rack, configured: true };
  },
};

const useConnect = (): Device.SelectConnect => {
  const openConnect = useConnectModal();
  return {
    title: NETWORK.title,
    open: () => openConnect(),
    resource: can.bus.TYPE_RESOURCE_ID,
  };
};

const Any = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

const NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: SOURCE.retrieve,
  Any,
};

/** @returns what a task form with no CAN bus offers. */
export const useNoneSelected = (): Device.NoneSelectedParams => ({
  emptyContent: EMPTY_CONTENT,
  connect: useConnect(),
  source: NONE_SELECTED_SOURCE,
});

/** Selects the CAN bus of a task form. */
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

/** The CAN bus with the key, which a task form can always render against. */
export const useConfigured = (query: { key: can.bus.Key }) => ({
  ...use(query),
  configured: true,
});
