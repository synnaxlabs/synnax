// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Port } from "@/feature/serial/port";
import { PREFIX, READ_SCHEMAS, WRITE_SCHEMAS } from "@/feature/serial/task/types";
import { Bus } from "@/platform/bus";

export const { INTEGRATION, COMMANDS, ContextMenuItems, TASK_ITEMS } =
  Bus.createIntegration({
    prefix: PREFIX,
    name: "serial",
    network: Port.NETWORK,
    // A port holds its path and line, so it is always configured.
    retrieveDevices: async (client, { rack, limit }) =>
      (
        await client.serial.ports.retrieve({
          ...(rack != null && { where: { rack: { eq: rack } } }),
          limit,
        })
      ).map(({ key }) => ({ key, configured: true })),
    read: READ_SCHEMAS,
    write: WRITE_SCHEMAS,
  });
