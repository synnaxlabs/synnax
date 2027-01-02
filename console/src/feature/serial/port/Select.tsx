// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/serial/port/Select.css";

import { serial } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";

import { NETWORK, useConnectModal } from "@/feature/serial/port/Connect";
import { use, useMultiple } from "@/feature/serial/port/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No serial devices connected";

const SelectList = Device.createTypedList<
  serial.port.RetrieveRequest,
  serial.port.Port,
  serial.port.RetrieveSingleParams
>({
  source: (client) => client.serial.ports,
  name: "Serial ports",
  resourceName: "device",
  schema: serial.port.portZ,
  block: "serial-port-select",
  detail: ({ path }) => <Location.Location value={path} format={NETWORK.location} />,
});

// A port holds its path and line, so it is always configured.
const SOURCE: Device.SelectSource = {
  typeName: "Serial port",
  List: SelectList,
  resourceID: serial.port.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.serial.ports.retrieve({ key });
    return { rack, configured: true };
  },
};

/** Selects the serial port of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: SOURCE,
  integration: NETWORK,
  emptyContent: EMPTY_CONTENT,
  resource: serial.port.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** The serial port with the key, which a task form can always render against. */
export const useConfigured = (query: { key: serial.port.Key }) => ({
  ...use(query),
  configured: true,
});
