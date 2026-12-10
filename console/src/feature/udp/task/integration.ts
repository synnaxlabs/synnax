// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Socket } from "@/feature/udp/socket";
import { PREFIX, READ_SCHEMAS, WRITE_SCHEMAS } from "@/feature/udp/task/types";
import { Bus } from "@/platform/bus";
import type { Task } from "@/platform/task";

const retrieveDevices: Task.CreateUseCreateParams["retrieveDevices"] = async (
  client,
  { rack, limit },
) =>
  (
    await client.udp.sockets.retrieve(
      rack == null ? { limit } : { where: { rack: { eq: rack } }, limit },
    )
  ).map(({ key }) => ({ key, configured: true }));

export const { INTEGRATION, COMMANDS, ContextMenuItems, TASK_ITEMS } =
  Bus.createIntegration({
    prefix: PREFIX,
    name: "UDP",
    network: Socket.NETWORK,
    retrieveDevices,
    read: READ_SCHEMAS,
    write: WRITE_SCHEMAS,
  });
