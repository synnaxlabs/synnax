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
import { createOf, reduceAll } from "@/ethercat/master/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/ethercat/master/actions.gen";
import {
  type Key,
  keyZ,
  type Master,
  masterZ,
  type New,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  statusZ,
} from "@/ethercat/master/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ethercat/master/where.gen";
import { query } from "@/query";
import type { status } from "@/status";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ethercat_master_set";
export const ACTION_CHANNEL_NAME = "sy_ethercat_master_action_set";
export const DELETE_CHANNEL_NAME = "sy_ethercat_master_delete";

type Stored = Omit<Master, "status">;

const createReqZ = z.object({ masters: masterZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ masters: masterZ.array() });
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

const stripStatus = ({ status: _, ...master }: Master): Stored => master;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  statuses: status.Client;
}

/** Client creates, retrieves, and deletes EtherCAT masters. */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Stored,
  Master,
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
      statuses.ownerKeys(event, "ethercat_master");
    // The status table is the single home of statuses.
    const store = cache.createTable<Key, Stored>({
      name: "ethercat.master",
      fetch: async (keys) =>
        (
          await this.fetchThrough({ ...query.keysRequest(keys), includeStatus: true })
        ).map(stripStatus),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a master reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Stored, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      applied: async () => await cache.applied(),
      send: actions.sender(
        cfg.unary,
        "/ethercat/master/dispatch",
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
    const composed = cache.derive<Key, Stored, Master>({
      name: "ethercat.master.composed",
      source: store,
      compose: (record) => this.compose(record, true),
      triggers: [query.deriveTrigger(statusStore, (event) => affectedKeys(event))],
    });
    statuses.holdOwned(store, resourceID);
    const single = cache.queries<SingleQuery, Master, Key, Master>({
      name: "ethercat.master",
      table: composed,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records, q) =>
        q.includeStatus === true ? records[0] : stripStatus(records[0]),
      keyOf: (q) => q.key,
      // The stream and status-free fetches cache masters with no status.
      covers: (d, q) => q.includeStatus !== true || d.status != null,
      single: true,
    });
    super(cache, {
      name: "ethercat.master",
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
   * Creates the masters. The Core gives each new master a pending status.
   * @throws {ValidationError} if a master is invalid, its rack does not exist, or a
   * master with its key exists.
   */
  async create(master: New, opts?: query.WriteOptions): Promise<Master>;
  async create(masters: New[], opts?: query.WriteOptions): Promise<Master[]>;
  async create(
    masters: New | New[],
    opts: query.WriteOptions = {},
  ): Promise<Master | Master[]> {
    const isSingle = !Array.isArray(masters);
    const normalized = array.toArray(masters).map((m) => masterZ.parse(m));
    const rollbacks = [this.store.set(normalized.map(stripStatus))];
    const { store: statuses } = this.cfg.statuses;
    // A status streamed during the request is newer than the reply.
    const res = await this.dispatcher.create(
      normalized.map(({ key }) => key),
      async (dispatchKey) =>
        await statuses.track(async (since) => {
          const res = await query.optimistic({
            rollbacks,
            onOptimistic: opts.onOptimistic,
            commit: async () =>
              await this.cfg.unary.send(
                "/ethercat/master/create",
                { masters: normalized, dispatchKey },
                createReqZ,
                createResZ,
              ),
          });
          res.masters.forEach(({ status: st }) => {
            if (st != null) statuses.ingest(st, { since });
          });
          return res;
        }),
    );
    this.store.set(res.masters.map(stripStatus));
    return isSingle ? res.masters[0] : res.masters;
  }

  /**
   * Applies the actions to the cached master until the Core echoes them, and sends them
   * to the Core to apply in one transaction. Paths and values take the snake_case form
   * that the Core stores.
   * @throws {Error} if the cached master cannot hold an action, before any send.
   * @throws {NotFoundError} if the master does not exist.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /** Deletes the masters with their statuses and the slaves on their buses. */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => [this.store.delete(keysArr)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/ethercat/master/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /** Subscribes to every master set delivered to the cache. Statuses excluded. */
  onSet(handler: (master: Stored) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "set") handler(event.value);
    });
  }

  /** Subscribes to every master delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "delete") handler(event.key);
    });
  }

  private compose(cached: Stored, includeStatus: boolean): Master {
    if (!includeStatus) return cached;
    const parsed = statusZ.safeParse(this.cfg.statuses.ownedBy(resourceID(cached.key)));
    return parsed.success ? { ...cached, status: parsed.data } : cached;
  }

  private async fetchThrough(
    req: RetrieveParams | OneParams | FilterParams,
  ): Promise<Master[]> {
    const { store: statuses } = this.cfg.statuses;
    return await this.store.track(
      async (since) =>
        await statuses.track(async (statusSince) => {
          const { masters, seq } = await this.cfg.unary.send(
            "/ethercat/master/retrieve",
            req,
            retrieveParamsZ,
            retrieveResponseZ,
          );
          this.store.ingest(masters.map(stripStatus), { since, seq });
          masters.forEach(({ status: st }) => {
            if (st != null) statuses.ingest(st, { since: statusSince });
          });
          return masters;
        }),
    );
  }

  private async fetchSingle(q: SingleQuery): Promise<Stored> {
    // The refresh covers a cached master whose status has not synced.
    const masters = await this.store.retrieve([q.key], {
      refresh: q.includeStatus === true,
    });
    util.checkForMultipleOrNoResults(
      "EtherCAT master",
      { where: { key: { eq: q.key } } },
      masters,
      true,
    );
    return masters[0];
  }
}
