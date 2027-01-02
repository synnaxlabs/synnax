// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, uuid } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { query } from "@/query";
import { type Action, actionZ, set } from "@/ranger/metadata/actions.gen";
import { createPairKey } from "@/ranger/metadata/payload";
import { type Pair, pairZ } from "@/ranger/metadata/types.gen";
import { type Key, keyZ } from "@/ranger/types.gen";

const retrieveReqZ = z.object({ range: keyZ, keys: z.string().array() });
const retrieveResZ = z.object({ pairs: pairZ.array().default(() => []) });
const createReqZ = z.object({ pairs: pairZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ pairs: pairZ.array() });
const dispatchReqZ = actions.dispatchReqZ(z.string(), actionZ);
const deleteReqZ = z.object({ range: keyZ, keys: z.string().array() });

export class Client {
  private readonly rangeKey: Key;
  private readonly client: UnaryClient;
  private readonly pairs: query.Table<string, Pair>;

  constructor(rng: Key, client: UnaryClient, pairs: query.Table<string, Pair>) {
    this.rangeKey = rng;
    this.client = client;
    this.pairs = pairs;
  }

  /** @throws {NotFoundError} if a key has no pair on the range. */
  async get(key: string): Promise<string>;
  async get(keys: string[]): Promise<Record<string, string>>;
  async get(keys: string | string[]): Promise<string | Record<string, string>> {
    const res = await this.client.send(
      "/range/metadata/retrieve",
      { range: this.rangeKey, keys: array.toArray(keys) },
      retrieveReqZ,
      retrieveResZ,
    );
    if (typeof keys === "string") return res.pairs[0].value;
    return Object.fromEntries(res.pairs.map((pair) => [pair.key, pair.value]));
  }

  async list(): Promise<Record<string, string>> {
    return await this.get([]);
  }

  /**
   * Creates pairs on the range. Change the value of a pair with set.
   * @throws {PathError} if the range has a pair with one of the keys. The path is the
   * position of the pair and `key`.
   */
  async create(key: string, value: string, opts?: query.WriteOptions): Promise<void>;
  async create(pairs: Record<string, string>, opts?: query.WriteOptions): Promise<void>;
  async create(
    key: string | Record<string, string>,
    valueOrOpts: string | query.WriteOptions = "",
    opts: query.WriteOptions = {},
  ): Promise<void> {
    let pairs: Pair[];
    if (typeof key === "string")
      pairs = [{ range: this.rangeKey, key, value: valueOrOpts as string }];
    else {
      pairs = Object.entries(key).map(([k, v]) => ({
        range: this.rangeKey,
        key: k,
        value: v,
      }));
      if (typeof valueOrOpts === "object") opts = valueOrOpts;
    }
    // Pair.key is the bare key; the table is keyed by createPairKey, so keyed-object
    // set would mis-key entries.
    const apply = (since?: query.Stamp) =>
      pairs.map((p) => this.pairs.set(createPairKey(p), p, { since }));
    await query.optimistic({
      rollbacks: apply(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.pairs.track(async (since) => {
          await this.client.send(
            "/range/metadata/create",
            { pairs, dispatchKey: uuid.create() },
            createReqZ,
            createResZ,
          );
          apply(since);
        }),
    });
  }

  /**
   * Applies path actions to the pair with the key in one transaction.
   * @throws {NotFoundError} if the range has no pair with the key.
   */
  async dispatch(key: string, acts: Action | Action[]): Promise<void> {
    await this.client.send(
      "/range/metadata/dispatch",
      {
        key: createPairKey({ range: this.rangeKey, key }),
        dispatchKey: uuid.create(),
        actions: array.toArray(acts),
      },
      dispatchReqZ,
      z.unknown(),
    );
  }

  /**
   * Sets the value of the pair with the key.
   * @throws {NotFoundError} if the range has no pair with the key.
   */
  async set(key: string, value: string, opts: query.WriteOptions = {}): Promise<void> {
    const pair: Pair = { range: this.rangeKey, key, value };
    const pairKey = createPairKey(pair);
    await query.optimistic({
      rollbacks: [this.pairs.set(pairKey, pair)],
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.pairs.track(async (since) => {
          await this.dispatch(key, set({ path: ["value"], value }));
          this.pairs.set(pairKey, pair, { since });
        }),
    });
  }

  async delete(key: string | string[], opts: query.WriteOptions = {}): Promise<void> {
    const keys = array.toArray(key);
    const drop = () => [
      this.pairs.delete(
        keys.map((k) => createPairKey({ range: this.rangeKey, key: k })),
      ),
    ];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.client.send(
          "/range/metadata/delete",
          { range: this.rangeKey, keys },
          deleteReqZ,
          z.unknown(),
        ),
    });
    drop();
  }
}
