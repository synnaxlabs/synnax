// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/opcua/server/SelectTyped.css";

import { opcua } from "@synnaxlabs/client";
import { Location, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { NETWORK } from "@/feature/opcua/server/Connect";
import { useMultiple } from "@/feature/opcua/server/queries";
import { Device } from "@/platform/device";

const SelectList = Device.createTypedList<
  opcua.server.RetrieveRequest,
  opcua.server.Server,
  opcua.server.RetrieveSingleParams
>({
  source: (client) => client.opcua.servers,
  name: "OPC UA servers",
  resourceName: "OPC UA server",
  schema: opcua.server.serverZ,
  block: "opcua-server-select",
  detail: ({ connection }) => (
    <Location.Location value={connection.endpoint} format={NETWORK.location} />
  ),
});

/**
 * Lists and reads OPC UA servers from the typed server table. A server holds its whole
 * connection, so it is always configured.
 */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectList,
  resourceID: opcua.server.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.opcua.servers.retrieve({ key });
    return { rack, configured: true };
  },
};

const TypedAny = ({ children }: Device.AnyProps): ReactElement => {
  const isUsable = Project.useDocumentFilter();
  return children(useMultiple({}).some(isUsable));
};

/** Reads the typed OPC UA servers for a task form with no server. */
export const TYPED_NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: TYPED_SOURCE.retrieve,
  Any: TypedAny,
};
