// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uniqueName } from "@synnaxlabs/x/testutil";
import * as z from "zod";

import type { channel } from "@/channel";
import type Synnax from "@/client";
import type { task } from "@/task";

/**
 * Creates a Modbus read task that reads no channel and has a tare for each of channels.
 * The delete of one of them removes its tare from the task.
 */
export const createTaredTask = async (
  client: Synnax,
  channels: channel.Key[],
  name: string = uniqueName("tared"),
): Promise<task.Task> => {
  const rack = await client.racks.create({ name: uniqueName("rack") });
  const created = await rack.createTask({
    name,
    type: "modbus_read",
    config: { channels: [] },
  });
  // The Driver stores a tare, so no client method does.
  // eslint-disable-next-line dot-notation -- the transport of a client is private
  await client["transport"].unary.send(
    "/task/tare",
    {
      key: created.key,
      tares: channels.map((ch) => ({ channel: ch, offset: 1 })),
      clear: [],
    },
    z.object({ key: z.string(), tares: z.unknown(), clear: z.unknown() }),
    z.object({}),
  );
  return created;
};
