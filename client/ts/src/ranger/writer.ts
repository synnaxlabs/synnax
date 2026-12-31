// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import {
  attachWarningZ,
  type Key,
  keyZ,
  type New,
  newZ,
  type Payload,
  payloadZ,
} from "@/ranger/types.gen";

const createReqZ = z.object({ ranges: newZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ ranges: payloadZ.array() });

const deleteReqZ = z.object({ keys: keyZ.array() });
const deleteResZ = z.object({});

const attachConfigurationReqZ = z.object({ key: keyZ });
const attachConfigurationResZ = z.object({
  range: payloadZ,
  warnings: attachWarningZ.array(),
});
type AttachConfigurationResponse = z.infer<typeof attachConfigurationResZ>;

/**
 * Creates and deletes ranges, and records on a range the commit that the Core applied.
 * Reach it through `client.ranges`.
 */
export class Writer {
  client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  /**
   * Creates the ranges. The Core stamps dispatchKey onto the create broadcasts, so the
   * client that sent them recognizes their echo.
   */
  async create(ranges: New[], dispatchKey: string): Promise<Payload[]> {
    const res = await this.client.send(
      "/range/create",
      { ranges, dispatchKey },
      createReqZ,
      createResZ,
    );
    return res.ranges;
  }

  /** Stores the commit that each unit of the Core last applied on the range. */
  async attachConfiguration(key: Key): Promise<AttachConfigurationResponse> {
    return await this.client.send(
      "/range/attach-configuration",
      { key },
      attachConfigurationReqZ,
      attachConfigurationResZ,
    );
  }

  async delete(keys: string[]): Promise<void> {
    await this.client.send("/range/delete", { keys }, deleteReqZ, deleteResZ);
  }
}
