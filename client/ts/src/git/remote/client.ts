// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { createOf, reduceAll } from "@/git/remote/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/git/remote/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type Remote,
  remoteZ,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/git/remote/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/git/remote/where.gen";
import { query } from "@/query";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_git_remote_action_set";
export const DELETE_CHANNEL_NAME = "sy_git_remote_delete";

const createReqZ = z.object({ remotes: remoteZ.array() });
const createResZ = z.object({ remotes: remoteZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

export type RetrieveSingleParams = { key: Key };
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Client connects a Core to the Git repository of its configuration. A Core has one Git
 * remote at most. A status with the remote as its owner tells how the last fetch went.
 */
export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Remote> {
  private readonly unary: UnaryClient;
  private readonly store: query.Table<Key, Remote>;
  private readonly dispatcher: actions.Controller<Key, Remote, Action>;

  constructor({ unary, cache }: ClientConfig) {
    const store = cache.createTable<Key, Remote>({
      name: "Git remotes",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a remote reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Remote, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(unary, "/git/remote/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "Git remote",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (remote, req) => matches(remote, req.where),
        serverComputed: (req) => serverComputed(req.where),
      },
    });
    this.unary = unary;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  /**
   * Connects the Core to a repository. The Core fetches it at once, and then once a
   * minute.
   * @throws {ValidationError} if a field of the remote is invalid, or the Core has a
   * remote already.
   * @throws {AccessDeniedError} if the caller may not create a remote.
   */
  async create(remote: New): Promise<Remote> {
    return await this.store.track(async (since) => {
      const res = await this.unary.send(
        "/git/remote/create",
        { remotes: [remote] },
        createReqZ,
        createResZ,
      );
      this.store.set(res.remotes, { since });
      return res.remotes[0];
    });
  }

  /**
   * Applies the actions to the cached remote until the Core echoes them, and sends them
   * to the Core to apply in one transaction. The Core then fetches the repository at
   * once.
   * @throws {Error} if the cached remote cannot hold an action, before any send.
   * @throws {ValidationError} if the remote cannot hold an action.
   * @throws {NotFoundError} if the remote does not exist.
   * @throws {AccessDeniedError} if the caller may not update the remote.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /**
   * Disconnects the Core from the repository. The secrets and certificates of the
   * remote stay.
   * @throws {AccessDeniedError} if the caller may not delete the remote.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.unary.send("/git/remote/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  private async execRetrieve(req: RetrieveRequest): Promise<query.Answer<Remote>> {
    const res = await this.unary.send(
      "/git/remote/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.remotes, seq: res.seq };
  }
}
