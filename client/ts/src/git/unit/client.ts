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

import { type Unit, unitZ } from "@/git/unit/types.gen";
import { query } from "@/query";

const KEY = "units";

/**
 * The channel the Core announces new units on. A sample holds no unit, so the client
 * rereads them through the permission check of the retrieve endpoint.
 */
export const SET_CHANNEL_NAME = "sy_git_unit_set";

const RETRIEVE_ENDPOINT = "/git/unit/retrieve";

const retrieveResZ = z.object({ units: unitZ.array() });

interface Entry {
  key: typeof KEY;
  units: Unit[];
}

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Client tells how far each project, and the Global tier, is behind the Git branch that
 * the Core follows.
 */
export class Client {
  private readonly space: query.Retrieves<typeof KEY, Unit[]>;

  constructor({ unary, cache }: ClientConfig) {
    const table = cache.createTable<typeof KEY, Entry>({
      name: "Git units",
      fetch: async () => {
        const { units } = await unary.send(
          RETRIEVE_ENDPOINT,
          undefined,
          z.void(),
          retrieveResZ,
        );
        return [{ key: KEY, units }];
      },
      listen: [query.createFetchListener(SET_CHANNEL_NAME, z.literal(KEY))],
    });
    this.space = cache.queries<typeof KEY, Unit[], typeof KEY, Entry>({
      name: "Git units",
      table,
      fetch: async () => {
        await table.retrieve([KEY], { refresh: true });
        return [KEY];
      },
      compose: ([{ units }]) => units,
      keyOf: (key) => key,
      single: true,
    });
  }

  /**
   * Retrieves each project that has applied a commit and that the caller may retrieve,
   * and the Global tier when it has applied one. The states are as of the last fetch of
   * the remote. The list is empty when the Core follows no branch, or did not fetch it
   * yet.
   */
  async retrieve(): Promise<Unit[]> {
    return await this.space.retrieve(KEY);
  }

  /** Returns the live list. It stays current while a handler is subscribed. */
  watch(): query.Live<Unit[]> {
    return this.space.watch(KEY);
  }
}
