// Copyright 2027 Synnax Labs, Inc.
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
import { createOf, encode, reduceAll } from "@/color/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/color/actions.gen";
import {
  type Key,
  keyZ,
  type Named,
  namedZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/color/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/color/where.gen";
import { group } from "@/group";
import { project } from "@/project";
import { query } from "@/query";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_color_action_set";
export const DELETE_CHANNEL_NAME = "sy_color_delete";

const LINES: Lines = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

const createReqZ = z.object({
  colors: namedZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ colors: namedZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const retrieveBuiltinsResZ = z.object({ colors: namedZ.array() });
const emptyZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one named color. */
export type RetrieveSingleParams = { key: Key };
/** Everything a retrieval of many named colors can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a retrieval of one or many named colors. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, changes, and deletes named colors on a Core. Reach it through
 * `client.colors`.
 */
export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Named> {
  readonly type: string = "color";
  /** The named color table. */
  readonly store: query.Table<Key, Named>;
  private readonly unary: UnaryClient;
  private readonly dispatcher: actions.Controller<Key, Named, Action>;
  /** Builds requests that move named colors between palettes. */
  readonly setGroupRequest: group.MoveRequest<Key>;
  readonly setGroup: group.SetGroup<Key>;

  constructor({ unary, cache }: ClientConfig) {
    const store = cache.createTable<Key, Named>({
      name: "named colors",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
      inline: ({ light, project }) => ({
        value: { type: "fixed", value: light },
        project,
      }),
    });
    // Every write to a named color reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Named, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(unary, "/color/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      encode: actions.createEncodeAll(reduceAll, encode),
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "color",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (named, req) => matches(LINES, named, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.unary = unary;
    this.store = store;
    this.dispatcher = dispatcher;
    this.setGroupRequest = group.createMoveRequest((key, acts) =>
      dispatcher.request("/color/dispatch", key, acts, dispatchResZ),
    );
    this.setGroup = group.createSetGroup(unary, this.setGroupRequest);
  }

  async create(named: New, opts?: query.CreateOptions<Named[]>): Promise<Named>;
  async create(named: New[], opts?: query.CreateOptions<Named[]>): Promise<Named[]>;
  async create(
    named: New | New[],
    opts: query.CreateOptions<Named[]> = {},
  ): Promise<Named | Named[]> {
    const isMany = Array.isArray(named);
    const optimistic = array
      .toArray(named)
      .map((n) => zod.parse(namedZ, n, { label: "named color" }));
    const created = await this.dispatcher.createDocs(
      optimistic,
      opts,
      async (dispatchKey) =>
        (
          await this.unary.send(
            "/color/create",
            { colors: optimistic, dispatchKey, renameIfTaken: opts.renameIfTaken },
            createReqZ,
            createResZ,
          )
        ).colors,
    );
    return isMany ? created : created[0];
  }

  /**
   * Applies actions to the cached named color and sends them to the Core.
   * @throws {NotCachedError} if the named color is not cached, before any change.
   * @throws {Error} if the named color cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached named color drops the actions.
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

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.unary.send("/color/delete", { keys }, deleteReqZ, emptyZ),
    });
  }

  /** Builds a batch entry that deletes the named colors. */
  deleteRequest(keys: Key | Key[]): batch.Request<z.infer<typeof deleteReqZ>> {
    const payload = { keys: array.toArray(keys) };
    return {
      endpoint: "/color/delete",
      payload,
      table: this.store,
      apply: () => this.store.delete(payload.keys),
    };
  }

  /**
   * Builds a batch entry that sets the position of the named color in its palette. The
   * entry's cache write moves the cached named color.
   */
  setPositionRequest(
    key: Key,
    position: string,
  ): batch.Request<actions.DispatchPayload<Key, Action>> {
    return {
      endpoint: "/color/dispatch",
      payload: { key, actions: [set({ path: ["position"], value: position })] },
      table: this.store,
      apply: () => {
        const prev = this.store.get(key)?.position;
        query.partialUpdate(this.store, key, { position });
        return () => query.partialUpdate(this.store, key, { position: prev });
      },
    };
  }

  /**
   * Returns the named colors that the Core ships, with their shipped values. A stored
   * built-in can differ from its shipped values, because users can edit it.
   */
  async retrieveBuiltins(): Promise<Named[]> {
    const res = await this.unary.send(
      "/color/retrieve-builtins",
      {},
      emptyZ,
      retrieveBuiltinsResZ,
    );
    return res.colors;
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Named>> {
    const res = await this.unary.send(
      "/color/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.colors, seq: res.seq };
  }
}
