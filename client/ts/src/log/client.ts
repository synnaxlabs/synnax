// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { group } from "@/group";
import { createOf, kindOf, reduceAll } from "@/log/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/log/actions.gen";
import {
  type Key,
  keyZ,
  type Log,
  logZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/log/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/log/where.gen";
import { project } from "@/project";
import { query } from "@/query";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_log_set";
export const DELETE_CHANNEL_NAME = "sy_log_delete";

const deleteReqZ = z.object({ keys: keyZ.array() });

const LINES: Lines = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);

export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;
export type RetrieveSingleParams = { key: Key };
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

const createReqZ = z.object({
  dispatchKey: z.string(),
  logs: logZ.array(),
});
const createResZ = z.object({ logs: logZ.array() });

const emptyResZ = z.object({});

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

export class Client extends actions.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Log,
  Action
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Log>;
  /**
   * Builds requests that move logs between groups. A move into a group of another
   * project also moves the log into that project.
   */
  readonly setGroupRequest: group.MoveRequest<Key>;
  /** Moves records into a group, or out of their group when the group is null. */
  readonly setGroup: group.SetGroup<Key>;
  /** Builds requests that move logs out of their group and into a project. */
  readonly setProjectRequest: project.MoveRequest<Key>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    // Dispatch mutates documents server-side, so fetched copies never clobber
    // a doc holding locally replayed edits: the table hydrates if-absent.
    const store = cache.createTable<Key, Log>({
      name: "logs",
      hydrate: "if-absent",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const dispatcher = new actions.Controller<Key, Log, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      reduce: reduceAll,
      send: actions.sender(cfg.unary, "/log/dispatch", dispatchReqZ, dispatchResZ),
      kindOf,
      createOf,
    });
    cache.listen(dispatcher.listener(SET_CHANNEL_NAME, scopedActionZ));
    super(cache, dispatcher, {
      name: "log",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (log, req) => matches(LINES, log, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    const build: group.EntryBuilder<Key> = (key, acts) =>
      dispatcher.request("/log/dispatch", key, acts, dispatchResZ);
    this.setGroupRequest = group.createMoveRequest(build);
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
    this.setProjectRequest = project.createMoveRequest(build);
  }

  async create(log: New, opts?: query.WriteOptions<Log[]>): Promise<Log>;
  async create(logs: New[], opts?: query.WriteOptions<Log[]>): Promise<Log[]>;
  async create(
    logs: New | New[],
    opts: query.WriteOptions<Log[]> = {},
  ): Promise<Log | Log[]> {
    const isMany = Array.isArray(logs);
    const optimistic = array
      .toArray(logs)
      .map((l) => zod.parse(logZ, l, { label: "log" }));
    const res = await query.optimistic({
      rollbacks: [this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          optimistic.map(({ key }) => key),
          async (dispatchKey) =>
            await this.cfg.unary.send(
              "/log/create",
              { dispatchKey, logs: optimistic },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.logs);
    return isMany ? res.logs : res.logs[0];
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send("/log/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /** Subscribes to every log delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Log>> {
    const res = await this.cfg.unary.send(
      "/log/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.logs, seq: res.seq };
  }
}
