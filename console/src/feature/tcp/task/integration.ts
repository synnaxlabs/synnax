// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Server } from "@/feature/tcp/server";
import { PREFIX, READ_SCHEMAS, WRITE_SCHEMAS } from "@/feature/tcp/task/types";
import { Bus } from "@/platform/bus";

export const { INTEGRATION, COMMANDS, ContextMenuItems, TASK_ITEMS } =
  Bus.createIntegration({
    prefix: PREFIX,
    name: "TCP",
    network: Server.NETWORK,
    // A server holds its whole address, so it is always configured.
    retrieveDevices: async (client, { rack, limit }) =>
      (
        await client.tcp.servers.retrieve({
          ...(rack != null && { where: { rack: { eq: rack } } }),
          limit,
        })
      ).map(({ key }) => ({ key, configured: true })),
    read: READ_SCHEMAS,
    write: WRITE_SCHEMAS,
  });
