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
import { channel } from "@/channel";
import { query } from "@/query";
import type { resource } from "@/resource";
import { createOf, encode, reduceAll } from "@/retention/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/retention/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type Preview,
  previewZ,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Rule,
  ruleZ,
} from "@/retention/types.gen";
import { LINES } from "@/retention/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/retention/where.gen";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_retention_rule_action_set";
export const DELETE_CHANNEL_NAME = "sy_retention_rule_delete";

const createReqZ = z.object({ rules: ruleZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ rules: ruleZ.array() });
const previewReqZ = z.object({ rule: ruleZ });
const appliedReqZ = z.object({ keys: channel.keyZ.array() });
const appliedResZ = z.object({
  applied: z.object({ rule: ruleZ, channels: channel.keyZ.array() }).array(),
});
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one retention rule. */
export type RetrieveSingleParams = { key: Key };
/** Everything a retrieval of several retention rules can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a retention rule retrieval, single or multiple. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** A retention rule to create. */
export interface CreateInput extends Omit<New, "target"> {
  /**
   * The project, channel folder, or channel whose data the rule covers. Null is the
   * whole Core.
   */
  target: resource.ID | null;
}

// A rule that sets no keepLonger keeps the data inside ranges forever.
const parseInput = ({ target, keepLonger = [{}], ...rest }: CreateInput): Rule =>
  zod.parse(
    ruleZ,
    { ...rest, target: target ?? undefined, keepLonger },
    { label: "retention rule" },
  );

/** Config for {@link Client}. */
export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Creates, reads, edits, and deletes retention rules, which tell a Core how long to
 * keep its telemetry. Reach it through `client.retentionRules`.
 */
export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Rule> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Rule>;
  private readonly dispatcher: actions.Controller<Key, Rule, Action>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Rule>({
      name: "retentionRules",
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
        "/retention/rule/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      encode: actions.createEncodeAll(reduceAll, encode),
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "retention rule",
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
   * Creates retention rules. A rule starts to delete 24 hours after its create. A rule
   * that sets no `keepLonger` keeps the data inside ranges forever, and one with an
   * empty list keeps no range longer.
   * @throws {PathError} if a time is under one hour, or if a target already has a rule.
   * @throws {AccessDeniedError} if the caller may not create rules, or may not delete
   * the samples that a rule deletes.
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
          "/retention/rule/create",
          { rules: parsed, dispatchKey },
          createReqZ,
          createResZ,
        ),
    );
    this.store.set(res.rules);
    return isMany ? res.rules : util.requireFirst("retention rule", res.rules);
  }

  /**
   * Returns what a retention rule would delete and keep when it starts, or now when it
   * has started. The rule need not be saved: it takes the place of the rule that its
   * target has, if any. Saves and deletes nothing.
   * @throws {PathError} if a time is under one hour.
   * @throws {NotFoundError} if the target does not exist.
   * @throws {AccessDeniedError} if the caller may not delete the samples that the rule
   * deletes.
   */
  async preview(rule: CreateInput): Promise<Preview> {
    return await this.cfg.unary.send(
      "/retention/rule/preview",
      { rule: parseInput(rule) },
      previewReqZ,
      previewZ,
    );
  }

  /**
   * Returns the retention rule that applies to each channel: its own, or else that of
   * its folder, of a folder above, of its project, or of the whole Core. The `target`
   * of the rule tells where it comes from. A channel with no rule and a virtual
   * channel, which stores no data, are absent.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not read a channel.
   */
  async applied(
    channels: channel.Key | channel.Key[],
  ): Promise<Map<channel.Key, Rule>> {
    const { applied } = await this.cfg.unary.send(
      "/retention/rule/applied",
      { keys: array.toArray(channels) },
      appliedReqZ,
      appliedResZ,
    );
    return new Map(
      applied.flatMap(({ rule, channels }) => channels.map((key) => [key, rule])),
    );
  }

  /**
   * Applies actions to the cached rule and sends them to the Core. When they make a
   * time of the rule shorter, the rule waits 24 hours before it deletes.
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
   * Deletes retention rules. The next nearest rule of each channel then applies, or the
   * Core keeps the data when there is none. A key with no rule is not an error.
   * @throws {AccessDeniedError} if the caller may not delete the rules, or may not
   * delete the samples that a rule deletes.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send(
          "/retention/rule/delete",
          { keys },
          deleteReqZ,
          emptyResZ,
        ),
    });
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Rule>> {
    const res = await this.cfg.unary.send(
      "/retention/rule/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.rules, seq: res.seq };
  }
}
