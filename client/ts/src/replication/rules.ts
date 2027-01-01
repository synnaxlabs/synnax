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
import { ValidationError } from "@/errors";
import { query } from "@/query";
import { createOf, encode, reduceAll } from "@/replication/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/replication/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Rule,
  ruleZ,
} from "@/replication/types.gen";
import { LINES } from "@/replication/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/replication/where.gen";
import type { resource } from "@/resource";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_replication_rule_action_set";
export const DELETE_CHANNEL_NAME = "sy_replication_rule_delete";

const createReqZ = z.object({ rules: ruleZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ rules: ruleZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one replication rule. */
export type RetrieveSingleParams = { key: Key };
/** Everything a retrieval of several replication rules can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a replication rule retrieval, single or multiple. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** A replication rule to create. */
export interface CreateInput extends Omit<New, "target"> {
  /**
   * The project, channel folder, or channel whose samples go to the other Core. Null is
   * the whole Core.
   */
  target: resource.ID | null;
}

/**
 * @returns the rule that input describes.
 * @throws {ValidationError} if input has no target.
 */
export const parseInput = ({ target, ...rest }: CreateInput | Rule): Rule => {
  if (target === undefined)
    throw new ValidationError(
      "A replication rule needs a target. Null is the whole Core.",
    );
  return zod.parse(
    ruleZ,
    { ...rest, target: target ?? undefined },
    { label: "replication rule" },
  );
};

/** Config for {@link RuleClient}. */
export interface RuleClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, edits, and deletes replication rules, which tell a Core what to copy
 * to a linked Core. Reach it through `client.replication.rules`.
 */
export class RuleClient extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Rule
> {
  private readonly cfg: RuleClientConfig;
  private readonly store: query.Table<Key, Rule>;
  private readonly dispatcher: actions.Controller<Key, Rule, Action>;

  constructor(cfg: RuleClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Rule>({
      name: "replicationRules",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a rule reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Rule, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(
        cfg.unary,
        "/link/replication/rule/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      encode: actions.createEncodeAll(reduceAll, encode),
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "replication rule",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (rule, req) => matches(LINES, rule, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  /**
   * Creates replication rules. The Core starts to copy at once.
   * @throws {PathError} if a link has a rule for the target, or if a target, a part
   * that is left out, or the size of a group of samples is not valid.
   * @throws {AccessDeniedError} if the caller may not create rules, or may not read the
   * link or the samples that a rule copies.
   */
  async create(rule: CreateInput): Promise<Rule>;
  async create(rules: CreateInput[]): Promise<Rule[]>;
  async create(rules: CreateInput | CreateInput[]): Promise<Rule | Rule[]> {
    const isMany = Array.isArray(rules);
    const parsed = array.toArray(rules).map(parseInput);
    const res = await this.dispatcher.create(
      parsed.map(({ key }) => key),
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/link/replication/rule/create",
          { rules: parsed, dispatchKey },
          createReqZ,
          createResZ,
        ),
    );
    this.store.set(res.rules);
    return isMany ? res.rules : res.rules[0];
  }

  /**
   * Applies actions to the cached rule and sends them to the Core.
   * @throws {NotCachedError} if the rule is not cached, before any change.
   * @throws {Error} if the rule cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached rule drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the rule is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /**
   * Deletes replication rules. The next nearest rule of each channel then applies. The
   * other Core keeps its copies. A key with no rule is not an error.
   * @throws {AccessDeniedError} if the caller may not delete the rules, or may not read
   * the samples that a rule copies.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send(
          "/link/replication/rule/delete",
          { keys },
          deleteReqZ,
          emptyResZ,
        ),
    });
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Rule>> {
    const res = await this.cfg.unary.send(
      "/link/replication/rule/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.rules, seq: res.seq };
  }
}
