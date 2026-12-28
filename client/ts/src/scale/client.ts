// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import type { batch } from "@/batch";
import { project } from "@/project";
import { query } from "@/query";
import { createOf, encode, reduceAll } from "@/scale/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/scale/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Scale,
  scaleZ,
  TYPE_RESOURCE_ID,
} from "@/scale/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/scale/where.gen";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_scale_action_set";
export const DELETE_CHANNEL_NAME = "sy_scale_delete";

const createReqZ = z.object({
  scales: scaleZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ scales: scaleZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one scale. */
export type RetrieveSingleParams = {
  key: Key;
  /**
   * Fills `uses` with the records that use the scale and that the caller can
   * read.
   */
  includeUses?: boolean;
};
/** Everything a retrieval of many scales can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a retrieval of one or many scales. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, changes, and deletes scales on a Core. Reach it through
 * `client.scales`.
 */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Scale,
  Scale,
  RetrieveSingleParams,
  RetrieveSingleParams
> {
  readonly type: string = "scale";
  /** The scale table. */
  readonly store: query.Table<Key, Scale>;
  private readonly unary: UnaryClient;
  private readonly dispatcher: actions.Controller<Key, Scale, Action>;
  private readonly uses: query.Uses<Key, Scale, RetrieveRequest>;

  constructor({ unary, cache }: ClientConfig) {
    const store = cache.createTable<Key, Scale>({
      name: "scales",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const uses = new query.Uses<Key, Scale, RetrieveRequest>({
      name: "scale",
      cache,
      table: store,
      key: keyZ,
      retrieve: async (req) => await this.execRetrieve(req),
      request: (key) => ({ where: { key }, includeUses: true }),
      type: TYPE_RESOURCE_ID.type,
    });
    // Every write to a scale reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Scale, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(unary, "/scale/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      encode,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "scale",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await uses.fetch(req),
        matches: (scale, req) =>
          uses.match(scale, req, matches(project.MEMBER_LINES, scale, req.where)),
        serverComputed: (req) => serverComputed(project.MEMBER_LINES, req.where),
        triggers: [uses.trigger],
      },
      compose: (record, q) => uses.compose(record, q),
      single: uses.single,
    });
    this.unary = unary;
    this.store = store;
    this.dispatcher = dispatcher;
    this.uses = uses;
  }

  async create(scale: New, opts?: query.CreateOptions<Scale[]>): Promise<Scale>;
  async create(scales: New[], opts?: query.CreateOptions<Scale[]>): Promise<Scale[]>;
  async create(
    scales: New | New[],
    opts: query.CreateOptions<Scale[]> = {},
  ): Promise<Scale | Scale[]> {
    const isMany = Array.isArray(scales);
    const optimistic = array
      .toArray(scales)
      .map((s) => zod.parse(scaleZ, s, { label: "scale" }));
    const keys = optimistic.map(({ key }) => key);
    const res = await query.optimistic({
      // The uses land first, so a query that asks for them lists each new record.
      rollbacks: [this.uses.created(keys), this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          keys,
          async (dispatchKey) =>
            await this.unary.send(
              "/scale/create",
              {
                scales: optimistic,
                dispatchKey,
                renameIfTaken: opts.renameIfTaken,
              },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.scales);
    return isMany ? res.scales : res.scales[0];
  }

  /**
   * Builds a request that creates the scales, as create does, for
   * `client.batch.send`. Its cache write holds the scales.
   * @throws {ValidationError} if a scale has a bad shape.
   */
  createRequest(
    scales: New | New[],
    { renameIfTaken }: query.NameOptions = {},
  ): batch.Request<z.infer<typeof createReqZ>> {
    const parsed = array
      .toArray(scales)
      .map((s) => zod.parse(scaleZ, s, { label: "scale" }));
    const keys = parsed.map(({ key }) => key);
    const req = this.dispatcher.createRequest("/scale/create", keys, (dispatchKey) => ({
      scales: parsed,
      dispatchKey,
      renameIfTaken,
    }));
    return {
      ...req,
      apply: () => {
        // The uses land first, so a query that asks for them lists each new record.
        const unuse = this.uses.created(keys);
        const unset = this.store.set(parsed);
        const untrack = req.apply();
        return () => {
          untrack();
          unset();
          unuse();
        };
      },
      applyResponse: (res) => {
        req.applyResponse(res);
        this.store.set(zod.parse(createResZ, res, { label: "create response" }).scales);
      },
    };
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  /**
   * Applies actions to the cached scale and sends them to the Core.
   * @throws {NotCachedError} if the scale is not cached, before any change.
   * @throws {Error} if the scale cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached scale drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /**
   * Deletes the scales.
   * @throws {Error} if a record uses one. The Core then deletes none.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.unary.send("/scale/delete", { keys }, deleteReqZ, emptyZ),
    });
  }

  /** Builds a batch entry that deletes the scales. */
  deleteRequest(keys: Key | Key[]): batch.Request<z.infer<typeof deleteReqZ>> {
    const payload = { keys: array.toArray(keys) };
    return {
      endpoint: "/scale/delete",
      payload,
      apply: () => this.store.delete(payload.keys),
    };
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Scale>> {
    const res = await this.unary.send(
      "/scale/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.scales, seq: res.seq };
  }
}
