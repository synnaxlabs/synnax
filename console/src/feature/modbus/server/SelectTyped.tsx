// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/modbus/server/SelectTyped.css";

import { modbus } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";

import { NETWORK } from "@/feature/modbus/server/Connect";
import { Device } from "@/platform/device";

const DEFAULT_PORT = 502;

// Where the Driver reaches the server: its address, or its serial port.
const locationOf = (connection: modbus.server.Connection): string =>
  connection.transport === "rtu"
    ? connection.serialPort
    : Device.formatAddress(
        connection.address.host,
        connection.address.port ?? DEFAULT_PORT,
      );

const SelectList = Device.createTypedList<
  modbus.server.RetrieveRequest,
  modbus.server.Server,
  modbus.server.RetrieveSingleParams
>({
  source: (client) => client.modbus.servers,
  name: "Modbus servers",
  resourceName: "Modbus server",
  schema: modbus.server.serverZ,
  block: "modbus-server-select",
  detail: ({ connection }) => (
    <Location.Location value={locationOf(connection)} format={NETWORK.location} />
  ),
});

/**
 * Lists and reads Modbus servers from the typed server table. A server holds its whole
 * connection, so it is always configured.
 */
export const TYPED_SOURCE: Device.SelectSource = {
  typeName: "Modbus server",
  List: SelectList,
  resourceID: modbus.server.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.modbus.servers.retrieve({ key });
    return { rack, configured: true };
  },
};
