// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax, websocket } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

/** Creates a typed WebSocket server on the rack on the live Core. */
export const createServer = async (
  client: Synnax,
  rack: rack.Key,
): Promise<websocket.server.Server> =>
  await client.websocket.servers.create({
    rack,
    name: uniqueName("websocket_server"),
    transport: { type: "plaintext" },
    address: { host: "127.0.0.1", port: 8765 },
    path: "/stream",
  });
