// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax, tcp } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

/** Creates a typed TCP server on the rack on the live Core. */
export const createServer = async (
  client: Synnax,
  rack: rack.Key,
): Promise<tcp.server.Server> =>
  await client.tcp.servers.create({
    rack,
    name: uniqueName("tcp_server"),
    address: { host: "127.0.0.1", port: 5030 },
  });
