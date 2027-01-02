// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { query } from "@/query";
import { scopedActionZ } from "@/replication/actions.gen";
import {
  type Key,
  keyZ,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Rule,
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
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_replication_rule_action_set";
export const DELETE_CHANNEL_NAME = "sy_replication_rule_delete";

const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = util.requestInputZ(retrieveRequestZ, retrieveInputZ);

/** Names one replication rule. */
export type RetrieveSingleParams = { key: Key };
/** Everything a retrieval of several replication rules can filter on. */
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Params for a replication rule retrieval, single or multiple. */
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

/** Config for {@link RuleClient}. */
export interface RuleClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

/**
 * Reads and deletes replication rules, which tell a Core what to copy to a linked Core.
 * Only a replication policy of that linked Core makes or changes a rule. Reach it
 * through `client.replication.rules`.
 */
export class RuleClient extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Rule
> {
  private readonly cfg: RuleClientConfig;
  private readonly store: query.Table<Key, Rule>;

  constructor(cfg: RuleClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Rule>({
      name: "replicationRules",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [
        // The Core sends each new or changed rule whole.
        query.createSetListener(ACTION_CHANNEL_NAME, scopedActionZ, {
          value: ({ actions }) => actions.at(-1)?.create.rule,
        }),
        query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ),
      ],
    });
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
  }

  /**
   * Deletes replication rules. The next nearest rule of each channel then applies. The
   * other Core keeps its copies, and its policy makes the rule again only when a person
   * saves the policy. A key with no rule is not an error.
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
