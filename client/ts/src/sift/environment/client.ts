// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, filter } from "@synnaxlabs/x";
import { z } from "zod";

import { actions } from "@/actions";
import { query } from "@/query";
import { createOf, reduceAll } from "@/sift/environment/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/sift/environment/actions.gen";
import {
  type Environment,
  environmentZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  statusZ,
} from "@/sift/environment/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/sift/environment/where.gen";
import type { status } from "@/status";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_sift_environment_set";
export const ACTION_CHANNEL_NAME = "sy_sift_environment_action_set";
export const DELETE_CHANNEL_NAME = "sy_sift_environment_delete";

type Stored = Omit<Environment, "status">;

const createReqZ = z.object({ environments: environmentZ.array() });
const createResZ = z.object({ environments: environmentZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const filterParamsZ = retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape);
type FilterParams = query.RequestInput<typeof filterParamsZ>;
const requestParamsZ = filter.requestInputZ(retrieveRequestZ, filterParamsZ);

const retrieveMultiParamsZ = z.union([query.keysRequestZ(keyZ), requestParamsZ]);

type OneParams = query.OneInput<typeof retrieveMultiParamsZ>;

const singleRetrieveParamsZ = z
  .strictObject({ key: keyZ, includeStatus: z.boolean().optional() })
  .transform(({ key, includeStatus }): RetrieveRequest => ({
    where: { key: { eq: key } },
    includeStatus,
  }));

export type RetrieveSingleParams = z.input<typeof singleRetrieveParamsZ>;

const retrieveParamsZ = z.union([singleRetrieveParamsZ, requestParamsZ]);

type RetrieveParams = RetrieveSingleParams | RetrieveRequest;

type SingleQuery = { key: Key; includeStatus?: boolean };

const includesStatusZ = z.object({ includeStatus: z.literal(true) });

const SERVER_FIELDS = ["searchTerm", "limit", "after"] as const;

/** Drops includeStatus when unset so equivalent queries hash identically. */
const normalizeSingle = ({ key, includeStatus }: RetrieveSingleParams): SingleQuery =>
  includeStatus === true ? { key, includeStatus: true } : { key };

const singleQueryZ = z
  .union([
    z.strictObject({ key: keyZ, includeStatus: z.boolean().optional() }),
    keyZ.transform((key) => ({ key })),
  ])
  .transform(normalizeSingle);

const stripStatus = ({ status: _, ...environment }: Environment): Stored => environment;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  statuses: status.Client;
}

/** Client creates, retrieves, edits, and deletes Sift environments. */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Stored,
  Environment,
  RetrieveSingleParams,
  SingleQuery
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Stored>;
  private readonly dispatcher: actions.Controller<Key, Stored, Action>;

  constructor(cfg: ClientConfig) {
    const { cache, statuses } = cfg;
    const statusStore = statuses.store;
    const affectedKeys = (event: query.TableEvent<status.Key, status.Status>) =>
      statuses.ownerKeys(event, "sift_environment");
    // The status table is the single home of statuses.
    const store = cache.createTable<Key, Stored>({
      name: "sift.environment",
      fetch: async (keys) =>
        (
          await this.fetchThrough({ ...query.keysRequest(keys), includeStatus: true })
        ).map(stripStatus),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to an environment reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Stored, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      send: actions.sender(
        cfg.unary,
        "/sift/environment/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      createOf: (action) => {
        const created = createOf(action);
        return created == null ? undefined : stripStatus(created);
      },
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    const composed = cache.derive<Key, Stored, Environment>({
      name: "sift.environment.composed",
      source: store,
      compose: (record) => this.compose(record, true),
      triggers: [query.deriveTrigger(statusStore, (event) => affectedKeys(event))],
    });
    statuses.holdOwned(store, resourceID);
    const single = cache.queries<SingleQuery, Environment, Key, Environment>({
      name: "sift.environment",
      table: composed,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records, q) =>
        q.includeStatus === true ? records[0] : stripStatus(records[0]),
      keyOf: (q) => q.key,
      // The stream and status-free fetches cache environments with no status.
      covers: (d, q) => q.includeStatus !== true || d.status != null,
      single: true,
    });
    super(cache, {
      name: "sift.environment",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => (await this.fetchThrough(req)).map(stripStatus),
        matches: (d, req) => matches(d, req.where),
        serverComputed: (req) => serverComputed(req.where),
        serverFields: SERVER_FIELDS,
        triggers: [
          query.trigger(
            statusStore,
            (event, q: RetrieveRequest) =>
              q.includeStatus === true ? affectedKeys(event) : null,
            { contentOnly: true },
          ),
        ],
      },
      compose: (record, q) =>
        this.compose(record, includesStatusZ.safeParse(q).success),
      single: { schema: singleQueryZ, space: single },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  /**
   * Creates the environments. The Core gives each new environment an unknown status.
   * @throws {ValidationError} if an environment is invalid or its key exists, or if it
   * names a rack that does not run Sift, a client certificate with no private key, or
   * a file certificate or secret of another rack.
   */
  async create(environment: New, opts?: query.WriteOptions): Promise<Environment>;
  async create(environments: New[], opts?: query.WriteOptions): Promise<Environment[]>;
  async create(
    environments: New | New[],
    opts: query.WriteOptions = {},
  ): Promise<Environment | Environment[]> {
    const isSingle = !Array.isArray(environments);
    const normalized = array.toArray(environments).map((m) => environmentZ.parse(m));
    const apply = () => [this.store.set(normalized.map(stripStatus))];
    const { store: statuses } = this.cfg.statuses;
    // A status streamed during the request is newer than the reply.
    const res = await statuses.track(async (since) => {
      const res = await query.optimistic({
        rollbacks: apply(),
        onOptimistic: opts.onOptimistic,
        commit: async () =>
          await this.cfg.unary.send(
            "/sift/environment/create",
            { environments: normalized },
            createReqZ,
            createResZ,
          ),
      });
      res.environments.forEach(({ status: st }) => {
        if (st != null) statuses.ingest(st, { since });
      });
      return res;
    });
    this.store.set(res.environments.map(stripStatus));
    return isSingle ? res.environments[0] : res.environments;
  }

  /**
   * Applies the actions to the cached environment until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Paths and values take the snake_case
   * form that the Core stores.
   * @throws {Error} if the cached environment cannot hold an action, before any send.
   * @throws {NotFoundError} if the environment does not exist.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /** Deletes the environments with their statuses. */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => [this.store.delete(keysArr)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/sift/environment/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /** Subscribes to every environment set delivered to the cache. Statuses excluded. */
  onSet(handler: (environment: Stored) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "set") handler(event.value);
    });
  }

  /** Subscribes to every environment delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "delete") handler(event.key);
    });
  }

  private compose(cached: Stored, includeStatus: boolean): Environment {
    if (!includeStatus) return cached;
    const parsed = statusZ.safeParse(this.cfg.statuses.ownedBy(resourceID(cached.key)));
    return parsed.success ? { ...cached, status: parsed.data } : cached;
  }

  private async fetchThrough(
    req: RetrieveParams | OneParams | FilterParams,
  ): Promise<Environment[]> {
    const { store: statuses } = this.cfg.statuses;
    return await this.store.track(
      async (since) =>
        await statuses.track(async (statusSince) => {
          const { environments } = await this.cfg.unary.send(
            "/sift/environment/retrieve",
            req,
            retrieveParamsZ,
            retrieveResponseZ,
          );
          this.store.ingest(environments.map(stripStatus), { since });
          environments.forEach(({ status: st }) => {
            if (st != null) statuses.ingest(st, { since: statusSince });
          });
          return environments;
        }),
    );
  }

  private async fetchSingle(q: SingleQuery): Promise<Stored> {
    // The refresh covers a cached environment whose status has not synced.
    const environments = await this.store.retrieve([q.key], {
      refresh: q.includeStatus === true,
    });
    util.checkForMultipleOrNoResults(
      "Sift environment",
      { where: { key: { eq: q.key } } },
      environments,
      true,
    );
    return environments[0];
  }
}
