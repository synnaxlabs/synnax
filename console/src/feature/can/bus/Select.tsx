// Copyright 2027 Synnax Labs, Inc.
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

import { nameAdapter } from "@/feature/can/bus/adapter";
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
    <Location.Location value={nameAdapter(adapter)} format={NETWORK.location} />
  ),
});

// A bus holds its interface, so it is always configured.
const SOURCE: Device.SelectSource = {
  typeName: "CAN bus",
  List: SelectList,
  resourceID: can.bus.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.can.buses.retrieve({ key });
    return { rack, configured: true };
  },
};

/** Selects the CAN bus of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: SOURCE,
  integration: NETWORK,
  emptyContent: EMPTY_CONTENT,
  resource: can.bus.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** The CAN bus with the key, which a task form can always render against. */
export const useConfigured = (query: { key: can.bus.Key }) => ({
  ...use(query),
  configured: true,
});
