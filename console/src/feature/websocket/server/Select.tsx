// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/websocket/server/Select.css";

import { websocket } from "@synnaxlabs/client";
import { Location } from "@synnaxlabs/pluto";

import { NETWORK, useConnectModal } from "@/feature/websocket/server/Connect";
import { formatLocation } from "@/feature/websocket/server/location";
import { use, useMultiple } from "@/feature/websocket/server/queries";
import { Device } from "@/platform/device";

const EMPTY_CONTENT = "No WebSocket servers connected";

const SelectList = Device.createTypedList<
  websocket.server.RetrieveRequest,
  websocket.server.Server,
  websocket.server.RetrieveSingleParams
>({
  source: (client) => client.websocket.servers,
  name: "WebSocket servers",
  resourceName: NETWORK.title,
  schema: websocket.server.serverZ,
  block: "websocket-server-select",
  detail: (server) => (
    <Location.Location value={formatLocation(server)} format={NETWORK.location} />
  ),
});

// A server holds its whole URL, so it is always configured.
const SOURCE: Device.SelectSource = {
  typeName: "WebSocket server",
  List: SelectList,
  resourceID: websocket.server.resourceID,
  retrieve: async (client, key) => {
    const { rack } = await client.websocket.servers.retrieve({ key });
    return { rack, configured: true };
  },
};

/** Selects the WebSocket server of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: SOURCE,
  integration: NETWORK,
  emptyContent: EMPTY_CONTENT,
  resource: websocket.server.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});

/** The WebSocket server with the key, which a task form can always render against. */
export const useConfigured = (query: { key: websocket.server.Key }) => ({
  ...use(query),
  configured: true,
});
