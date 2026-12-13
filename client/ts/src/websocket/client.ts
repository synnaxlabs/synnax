// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocketServer } from "@/websocket/server";

/** Client groups the clients of the WebSocket resources. */
export class Client {
  readonly servers: websocketServer.Client;

  constructor(cfg: websocketServer.ClientConfig) {
    this.servers = new websocketServer.Client(cfg);
  }
}
