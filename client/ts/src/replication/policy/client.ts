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
import { query } from "@/query";
import { createOf, encode, reduceAll } from "@/replication/policy/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/replication/policy/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Policy,
  policyZ,
} from "@/replication/policy/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/replication/policy/where.gen";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_replication_policy_action_set";
export const DELETE_CHANNEL_NAME = "sy_replication_policy_delete";

const createReqZ = z.object({ policies: policyZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ policies: policyZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one replication policy. */
export type RetrieveSingleParams = { key: Key };
/** Everything a retrieval of several replication policies can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a replication policy retrieval, single or multiple. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** A replication policy to create. The Core sets when it was saved. */
export interface CreateInput extends Omit<New, "saved"> {}

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, edits, and deletes replication policies, which say what this Core
 * keeps a copy of. Reach it through `client.replication.policies`.
 */
export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Policy> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Policy>;
  private readonly dispatcher: actions.Controller<Key, Policy, Action>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Policy>({
      name: "replicationPolicies",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a policy reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Policy, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(
        cfg.unary,
        "/link/replication/policy/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      encode: actions.createEncodeAll(reduceAll, encode),
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "replication policy",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (policy, req) => matches(policy, req.where),
        serverComputed: (req) => serverComputed(req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  /**
   * Creates replication policies. Each linked Core gets them once it is connected, and
   * then starts to copy. The status of the policies on a link shows how far that is.
   * @throws {PathError} if a policy names nothing to copy, or if another policy copies
   * the same part of a Core.
   * @throws {AccessDeniedError} if the caller may not create policies and rules, or may
   * not read every link and every sample.
   */
  async create(policy: CreateInput): Promise<Policy>;
  async create(policies: CreateInput[]): Promise<Policy[]>;
  async create(policies: CreateInput | CreateInput[]): Promise<Policy | Policy[]> {
    const isMany = Array.isArray(policies);
    const parsed = array
      .toArray(policies)
      .map((p) => zod.parse(policyZ, p, { label: "replication policy" }));
    const res = await this.dispatcher.create(
      parsed.map(({ key }) => key),
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/link/replication/policy/create",
          { policies: parsed, dispatchKey },
          createReqZ,
          createResZ,
        ),
    );
    this.store.set(res.policies);
    return isMany ? res.policies : res.policies[0];
  }

  /**
   * Applies actions to the cached policy and sends them to the Core.
   * @throws {NotCachedError} if the policy is not cached, before any change.
   * @throws {Error} if the policy cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached policy drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the policy is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /**
   * Deletes replication policies. The linked Cores then stop to copy for them, and this
   * Core keeps its copies. A key with no policy is not an error.
   * @throws {AccessDeniedError} if the caller may not delete policies and rules, or may
   * not read every link and every sample.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send(
          "/link/replication/policy/delete",
          { keys },
          deleteReqZ,
          emptyResZ,
        ),
    });
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Policy>> {
    const res = await this.cfg.unary.send(
      "/link/replication/policy/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.policies, seq: res.seq };
  }
}
