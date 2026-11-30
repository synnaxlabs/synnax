// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, filter, id } from "@synnaxlabs/x";
import { z } from "zod";

import { actions } from "@/actions";
import { createOf, reduceAll } from "@/ni/chassis/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/ni/chassis/actions.gen";
import {
  type Chassis,
  chassisZ,
  type Key,
  keyZ,
  type New,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  statusZ,
  type Update,
  updateZ,
} from "@/ni/chassis/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/ni/chassis/where.gen";
import { query } from "@/query";
import type { status } from "@/status";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_ni_chassis_set";
export const ACTION_CHANNEL_NAME = "sy_ni_chassis_action_set";
export const DELETE_CHANNEL_NAME = "sy_ni_chassis_delete";

type Stored = Omit<Chassis, "status">;

const createReqZ = z.object({ chassis: chassisZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ chassis: chassisZ.array() });
const updateReqZ = z.object({ key: keyZ, update: updateZ });
const deleteReqZ = z.object({ keys: keyZ.array() });
const updateResZ = z.object({ chassis: chassisZ });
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

const stripStatus = ({ status: _, ...chassis }: Chassis): Stored => chassis;

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  statuses: status.Client;
}

/** Client creates, retrieves, updates, and deletes NI chassis. */
export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Stored,
  Chassis,
  RetrieveSingleParams,
  SingleQuery
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Stored>;
  private readonly send: actions.SendDispatch<Key, Action>;
  private readonly dispatcher: actions.Controller<Key, Stored, Action>;

  constructor(cfg: ClientConfig) {
    const { cache, statuses } = cfg;
    const statusStore = statuses.store;
    const affectedKeys = (event: query.TableEvent<status.Key, status.Status>) =>
      statuses.ownerKeys(event, "ni_chassis");
    // The status table is the single home of statuses.
    const store = cache.createTable<Key, Stored>({
      name: "ni.chassis",
      fetch: async (keys) =>
        (
          await this.fetchThrough({ ...query.keysRequest(keys), includeStatus: true })
        ).map(stripStatus),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const send = actions.sender(
      cfg.unary,
      "/ni/chassis/dispatch",
      dispatchReqZ,
      dispatchResZ,
    );
    // Every write to a chassis reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Stored, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      onError: cache.onError,
      onEpoch: (callback) => cache.onEpoch(callback),
      onStreamDown: (callback) => cache.onStreamDown(callback),
      send,
      reduce: reduceAll,
      createOf: (action) => {
        const created = createOf(action);
        return created == null ? undefined : stripStatus(created);
      },
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    const composed = cache.derive<Key, Stored, Chassis>({
      name: "ni.chassis.composed",
      source: store,
      compose: (record) => this.compose(record, true),
      triggers: [query.deriveTrigger(statusStore, (event) => affectedKeys(event))],
    });
    statuses.holdOwned(store, resourceID);
    const single = cache.queries<SingleQuery, Chassis, Key, Chassis>({
      name: "ni.chassis",
      table: composed,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records, q) =>
        q.includeStatus === true ? records[0] : stripStatus(records[0]),
      keyOf: (q) => q.key,
      // The stream and status-free fetches cache chassis with no status.
      covers: (d, q) => q.includeStatus !== true || d.status != null,
      single: true,
    });
    super(cache, {
      name: "ni.chassis",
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
    this.send = send;
    this.dispatcher = dispatcher;
  }

  /**
   * Creates the chassis. The Core gives each one an unknown status.
   * @throws {ValidationError} if a chassis is invalid, its key exists, or its rack
   * does not exist.
   */
  async create(chassis: New, opts?: query.WriteOptions): Promise<Chassis>;
  async create(chassis: New[], opts?: query.WriteOptions): Promise<Chassis[]>;
  async create(
    chassis: New | New[],
    opts: query.WriteOptions = {},
  ): Promise<Chassis | Chassis[]> {
    const isSingle = !Array.isArray(chassis);
    const normalized = array.toArray(chassis).map((c) => chassisZ.parse(c));
    const apply = () => [this.store.set(normalized.map(stripStatus))];
    const res = await this.dispatcher.create(
      normalized.map(({ key }) => key),
      async (dispatchKey) =>
        await query.optimistic({
          rollbacks: apply(),
          onOptimistic: opts.onOptimistic,
          commit: async () =>
            await this.cfg.unary.send(
              "/ni/chassis/create",
              { chassis: normalized, dispatchKey },
              createReqZ,
              createResZ,
            ),
        }),
    );
    this.store.set(res.chassis.map(stripStatus));
    return isSingle ? res.chassis[0] : res.chassis;
  }

  /**
   * Writes one field group to the chassis and keeps the other as stored. The update
   * replaces the whole group, so a field it leaves out is cleared, such as the serial
   * of an identity update.
   * @returns the chassis as the Core stored it, without its status.
   * @throws {NotFoundError} if the chassis does not exist.
   * @throws {ValidationError} if the update is invalid.
   */
  async update(key: Key, update: Update): Promise<Chassis> {
    const { chassis } = await this.cfg.unary.send(
      "/ni/chassis/update",
      { key, update },
      updateReqZ,
      updateResZ,
    );
    // The reply replaces the cached chassis, even when older stream actions arrived
    // during the request.
    this.store.set([stripStatus(chassis)]);
    return chassis;
  }

  /**
   * Renames the chassis.
   * @throws {NotFoundError} if the chassis does not exist.
   * @throws {PathError} if the name is empty.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached chassis until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Each action edits only its path, so
   * concurrent edits to different fields both survive. Paths and values take the
   * snake_case form that the Core stores.
   * @throws {Error} if the cached chassis cannot hold an action, before any send.
   * @throws {NotFoundError} if the chassis does not exist, even for no actions.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    const acts = array.toArray(actions);
    // The Controller skips an empty batch, but the Core checks that the key exists.
    if (acts.length === 0) await this.send(key, acts, id.create());
    else await this.dispatcher.send(key, acts);
  }

  /**
   * Deletes the chassis with their statuses and the devices they hold. The devices
   * leave the device cache when their deletes stream in.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => [this.store.delete(keysArr)];
    await query.optimistic({
      rollbacks: drop(),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/ni/chassis/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /**
   * Subscribes to every chassis set delivered to the cache, with where the set came
   * from and whether the chassis is new to the cache. Statuses excluded.
   */
  onSet(
    handler: (chassis: Stored, origin: query.SetOrigin, added: boolean) => void,
  ): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "set")
        handler(event.value, event.origin, event.added === true);
    });
  }

  /** Subscribes to every chassis delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return this.store.subscribe((event) => {
      if (event.variant === "delete") handler(event.key);
    });
  }

  private compose(cached: Stored, includeStatus: boolean): Chassis {
    if (!includeStatus) return cached;
    const parsed = statusZ.safeParse(this.cfg.statuses.ownedBy(resourceID(cached.key)));
    return parsed.success ? { ...cached, status: parsed.data } : cached;
  }

  private async fetchThrough(
    req: RetrieveParams | OneParams | FilterParams,
  ): Promise<Chassis[]> {
    const { store: statuses } = this.cfg.statuses;
    return await this.store.track(
      async (since) =>
        await statuses.track(async (statusSince) => {
          const { chassis } = await this.cfg.unary.send(
            "/ni/chassis/retrieve",
            req,
            retrieveParamsZ,
            retrieveResponseZ,
          );
          this.store.ingest(chassis.map(stripStatus), { since });
          chassis.forEach(({ status: st }) => {
            if (st != null) statuses.ingest(st, { since: statusSince });
          });
          return chassis;
        }),
    );
  }

  private async fetchSingle(q: SingleQuery): Promise<Stored> {
    // The refresh covers a cached chassis whose status has not synced.
    const chassis = await this.store.retrieve([q.key], {
      refresh: q.includeStatus === true,
    });
    util.checkForMultipleOrNoResults(
      "NI chassis",
      { where: { key: { eq: q.key } } },
      chassis,
      true,
    );
    return chassis[0];
  }
}
