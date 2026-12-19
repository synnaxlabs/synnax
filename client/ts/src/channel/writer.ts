// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import type { DataType } from "@synnaxlabs/x";
import * as z from "zod";

import type { New } from "@/channel/payload";
import { type Key, keyZ, type Payload, payloadZ } from "@/channel/types.gen";

const createReqZ = z.object({
  // A path is never written: the Core computes it from the folders.
  channels: payloadZ.omit({ path: true }).array(),
  retrieveIfNameExists: z.boolean(),
});
const createResZ = z.object({ channels: payloadZ.array() });

const deleteReqZ = z.object({
  keys: keyZ.array().optional(),
  names: payloadZ.shape.name.array().optional(),
});
const deleteResZ = z.object({ keys: keyZ.array().default(() => []) });

export interface DeleteProps extends z.input<typeof deleteReqZ> {}

export class Writer {
  private readonly client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  async create(channels: New[], retrieveIfNameExists: boolean): Promise<Payload[]> {
    const { channels: created } = await this.client.send(
      "/channel/create",
      {
        channels: channels.map((c) => ({
          ...c,
          dataType: c.dataType as DataType,
        })),
        retrieveIfNameExists,
      },
      createReqZ,
      createResZ,
    );
    return created;
  }

  /**
   * Deletes the channels at the keys and the paths of props, which the Core reads.
   * @returns the key of each channel that the Core deleted, the unused index of each
   * deleted calculated channel included.
   */
  async delete(props: DeleteProps): Promise<Key[]> {
    const { keys } = await this.client.send(
      "/channel/delete",
      props,
      deleteReqZ,
      deleteResZ,
    );
    return keys;
  }
}
