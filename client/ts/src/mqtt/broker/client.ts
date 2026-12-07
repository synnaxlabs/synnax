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
import { createOf, reduceAll } from "@/mqtt/broker/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
} from "@/mqtt/broker/actions.gen";
import {
  type Broker,
  brokerZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  statusZ,
} from "@/mqtt/broker/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/mqtt/broker/where.gen";
import { query } from "@/query";
import type { status } from "@/status";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_mqtt_broker_set";
export const DELETE_CHANNEL_NAME = "sy_mqtt_broker_delete";
export const ACTION_CHANNEL_NAME = "sy_mqtt_broker_action_set";

type Stored = Omit<Broker, "status">;

const createReqZ = z.object({ brokers: brokerZ.array() });
const createResZ = z.object({ brokers: brokerZ.array() });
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

const stripStatus = ({ status: _, ...broker }: Broker): Stored => broker;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  statuses: status.Client;
}

/** Client creates, retrieves, dispatches actions to, and deletes MQTT brokers. */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Stored,
  Broker,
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
      statuses.ownerKeys(event, "mqtt_broker");
    // The status table is the single home of statuses.
    const store = cache.createTable<Key, Stored>({
      name: "mqtt.brokers",
      fetch: async (keys) =>
        (
          await this.fetchThrough({ ...query.keysRequest(keys), includeStatus: true })
        ).map(stripStatus),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a broker reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Stored, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      applied: async () => await cache.applied(),
      send: actions.sender(
        cfg.unary,
        "/mqtt/broker/dispatch",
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
    const composed = cache.derive<Key, Stored, Broker>({
      name: "mqtt.broker.composed",
      source: store,
      compose: (record) => this.compose(record, true),
      triggers: [query.deriveTrigger(statusStore, (event) => affectedKeys(event))],
    });
    statuses.holdOwned(store, resourceID);
    const single = cache.queries<SingleQuery, Broker, Key, Broker>({
      name: "mqtt.broker",
      table: composed,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records, q) =>
        q.includeStatus === true ? records[0] : stripStatus(records[0]),
      keyOf: (q) => q.key,
      // The stream and status-free fetches cache brokers with no status.
      covers: (d, q) => q.includeStatus !== true || d.status != null,
      single: true,
    });
    super(cache, {
      name: "mqtt.broker",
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
   * Creates the brokers. The Core gives each one a pending status.
   * @throws {ValidationError} if a broker is invalid or its key exists, or if its rack,
   * password, or certificates do not exist.
   */
  async create(broker: New, opts?: query.WriteOptions): Promise<Broker>;
  async create(brokers: New[], opts?: query.WriteOptions): Promise<Broker[]>;
  async create(
    brokers: New | New[],
    opts: query.WriteOptions = {},
  ): Promise<Broker | Broker[]> {
    const isSingle = !Array.isArray(brokers);
    const normalized = array.toArray(brokers).map((b) => brokerZ.parse(b));
    const apply = () => [this.store.set(normalized.map(stripStatus))];
    const res = await query.optimistic({
      rollbacks: apply(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/mqtt/broker/create",
          { brokers: normalized },
          createReqZ,
          createResZ,
        ),
    });
    this.store.set(res.brokers.map(stripStatus));
    return isSingle ? res.brokers[0] : res.brokers;
  }

  /**
   * Applies the actions to the cached broker until the Core echoes them, and sends them
   * to the Core to apply in one transaction. Each action edits only its path, so
   * concurrent edits to different fields both survive. Paths and values take the
   * snake_case form that the Core stores. An empty list does nothing and sends nothing.
   * @throws {Error} if the cached broker cannot hold an action, before any send.
   * @throws {NotFoundError} if the broker does not exist.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /** Deletes the brokers with their statuses. */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => [this.store.delete(keysArr)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/mqtt/broker/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /**
   * Subscribes to every broker set delivered to the cache, with where the set came
   * from and whether the broker is new to the cache. Statuses excluded.
   */
  onSet(
    handler: (broker: Stored, origin: query.SetOrigin, added: boolean) => void,
  ): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "set")
        handler(event.value, event.origin, event.added === true);
    });
  }

  /** Subscribes to every broker delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "delete") handler(event.key);
    });
  }

  private compose(cached: Stored, includeStatus: boolean): Broker {
    if (!includeStatus) return cached;
    const parsed = statusZ.safeParse(this.cfg.statuses.ownedBy(resourceID(cached.key)));
    return parsed.success ? { ...cached, status: parsed.data } : cached;
  }

  private async fetchThrough(
    req: RetrieveParams | OneParams | FilterParams,
  ): Promise<Broker[]> {
    const { store: statuses } = this.cfg.statuses;
    return await this.store.track(
      async (since) =>
        await statuses.track(async (statusSince) => {
          const { brokers, seq } = await this.cfg.unary.send(
            "/mqtt/broker/retrieve",
            req,
            retrieveParamsZ,
            retrieveResponseZ,
          );
          this.store.ingest(brokers.map(stripStatus), { since, seq });
          brokers.forEach(({ status: st }) => {
            if (st != null) statuses.ingest(st, { since: statusSince });
          });
          return brokers;
        }),
    );
  }

  private async fetchSingle(q: SingleQuery): Promise<Stored> {
    // The refresh covers a cached broker whose status has not synced.
    const brokers = await this.store.retrieve([q.key], {
      refresh: q.includeStatus === true,
    });
    util.checkForMultipleOrNoResults(
      "MQTT broker",
      { where: { key: { eq: q.key } } },
      brokers,
      true,
    );
    return brokers[0];
  }
}
