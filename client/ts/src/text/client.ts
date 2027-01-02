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
import { createOf, encode, reduceAll } from "@/text/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/text/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Style,
  styleZ,
  TYPE_RESOURCE_ID,
} from "@/text/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/text/where.gen";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_text_style_action_set";
export const DELETE_CHANNEL_NAME = "sy_text_style_delete";

const createReqZ = z.object({
  textStyles: styleZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ textStyles: styleZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const retrieveBuiltinsResZ = z.object({ textStyles: styleZ.array() });
const emptyZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one text style. */
export type RetrieveSingleParams = {
  key: Key;
  /** Fills `uses` with the records that use the style and that the caller can read. */
  includeUses?: boolean;
};
/** Everything a retrieval of many text styles can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a retrieval of one or many text styles. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, changes, and deletes text styles on a Core. Reach it through
 * `client.textStyles`.
 */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Style,
  Style,
  RetrieveSingleParams,
  RetrieveSingleParams
> {
  readonly type: string = "text_style";
  /** The text style table. */
  readonly store: query.Table<Key, Style>;
  private readonly unary: UnaryClient;
  private readonly dispatcher: actions.Controller<Key, Style, Action>;
  private readonly uses: query.Uses<Key, Style, RetrieveRequest>;

  constructor({ unary, cache }: ClientConfig) {
    const store = cache.createTable<Key, Style>({
      name: "text styles",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
      inline: ({ size, weight, project }) => ({
        value: { type: "fixed", size, weight },
        project,
      }),
    });
    const uses = new query.Uses<Key, Style, RetrieveRequest>({
      name: "text style",
      cache,
      table: store,
      key: keyZ,
      retrieve: async (req) => await this.execRetrieve(req),
      request: (key) => ({ where: { key }, includeUses: true }),
      type: TYPE_RESOURCE_ID.type,
    });
    // Every write to a text style reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Style, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(unary, "/text/style/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      encode: actions.createEncodeAll(reduceAll, encode),
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "text style",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await uses.fetch(req),
        matches: (style, req) =>
          uses.match(style, req, matches(project.MEMBER_LINES, style, req.where)),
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

  async create(style: New, opts?: query.CreateOptions<Style[]>): Promise<Style>;
  async create(styles: New[], opts?: query.CreateOptions<Style[]>): Promise<Style[]>;
  async create(
    styles: New | New[],
    opts: query.CreateOptions<Style[]> = {},
  ): Promise<Style | Style[]> {
    const isMany = Array.isArray(styles);
    const optimistic = array
      .toArray(styles)
      .map((s) => zod.parse(styleZ, s, { label: "text style" }));
    const keys = optimistic.map(({ key }) => key);
    const created = await this.dispatcher.createDocs(
      optimistic,
      opts,
      async (dispatchKey) =>
        (
          await this.unary.send(
            "/text/style/create",
            { textStyles: optimistic, dispatchKey, renameIfTaken: opts.renameIfTaken },
            createReqZ,
            createResZ,
          )
        ).textStyles,
      // The uses land first, so a query that asks for them lists each new record.
      [this.uses.created(keys)],
    );
    return isMany ? created : util.requireFirst("text style", created);
  }

  /**
   * Applies actions to the cached text style and sends them to the Core.
   * @throws {NotCachedError} if the text style is not cached, before any change.
   * @throws {Error} if the text style cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached text style drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the text style is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /**
   * Deletes the text styles.
   * @throws {ValidationError} if one is built in. The Core then deletes none.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.unary.send("/text/style/delete", { keys }, deleteReqZ, emptyZ),
    });
  }

  /** Builds a batch entry that deletes the text styles. */
  deleteRequest(keys: Key | Key[]): batch.Request<z.infer<typeof deleteReqZ>> {
    const payload = { keys: array.toArray(keys) };
    return {
      endpoint: "/text/style/delete",
      payload,
      apply: () => this.store.delete(payload.keys),
    };
  }

  /**
   * Returns the text styles that the Core ships, with their shipped values. A stored
   * built-in can differ from its shipped values, because users can edit it.
   */
  async retrieveBuiltins(): Promise<Style[]> {
    const res = await this.unary.send(
      "/text/style/retrieve-builtins",
      {},
      emptyZ,
      retrieveBuiltinsResZ,
    );
    return res.textStyles;
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Style>> {
    const res = await this.unary.send(
      "/text/style/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.textStyles, seq: res.seq };
  }
}
