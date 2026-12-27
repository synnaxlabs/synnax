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

import type { connection } from "@/connection";

const RENAME_ENDPOINT = "/core/rename";

const renameReqZ = z.object({ name: z.string() });
const emptyResZ = z.object({});

export interface ClientParams {
  unary: UnaryClient;
  connection: connection.Handle;
}

export class Client {
  private readonly params: ClientParams;

  constructor(params: ClientParams) {
    this.params = params;
  }

  /**
   * Gives the Core a name, in place of any that it holds. Every client then reads it
   * from the details of its connection status. Anyone who can reach the Core sees the
   * name before a login, so do not put a secret in it.
   * @throws {ValidationError} if the name is empty or longer than 256 characters.
   * @throws {AccessDeniedError} if the caller lacks permission to name the Core.
   */
  async rename(name: string): Promise<void> {
    await this.params.unary.send(RENAME_ENDPOINT, { name }, renameReqZ, emptyResZ);
    this.params.connection.retryNow();
  }
}
