// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useConnectModal } from "@/feature/websocket/server/Connect";
import type { Link } from "@/platform/link";

/** Opens the connect form of the WebSocket server that a link names. */
export const useLink = (): Link.Handler => {
  const connect = useConnectModal();
  return async ({ client, key }) => {
    const { key: deviceKey } = await client.websocket.servers.retrieve({ key });
    void connect({ deviceKey });
  };
};
