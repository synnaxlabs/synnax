// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocket } from "@synnaxlabs/client";

import { Bus } from "@/platform/bus";

/** Keeps the channels of WebSocket task deploys in the reads and writes of a server. */
export const CHANNELS = Bus.createTypedChannelStore<
  websocket.server.Server,
  websocket.server.Action
>({
  retrieve: async (client, key) => await client.websocket.servers.retrieve({ key }),
  dispatch: async (client, key, actions) => {
    await client.websocket.servers.dispatch(key, actions);
  },
  set: websocket.server.set,
  remove: websocket.server.remove,
});
