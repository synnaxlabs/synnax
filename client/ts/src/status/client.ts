// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import {
  array,
  type destructor,
  filter,
  type record,
  scheduler,
  TimeSpan,
  uuid,
} from "@synnaxlabs/x";
import * as z from "zod";

import type { batch } from "@/batch";
import type { label } from "@/label";
import { query } from "@/query";
import { resource } from "@/resource";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  insert,
  remove,
  set,
} from "@/status/actions.gen";
import { labeling } from "@/status/labeling";
import { DELETE_CHANNEL_NAME, SET_CHANNEL_NAME } from "@/status/payload";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  type Status,
  statusZ,
} from "@/status/types.gen";
import { LINES } from "@/status/where";
import {
  compareCursors,
  cursor,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/status/where.gen";
import { util } from "@/util";

const setReqZ = <DetailsSchema extends z.ZodType = z.ZodNever>(
  detailsSchema?: DetailsSchema,
) => z.object({ statuses: statusZ({ details: detailsSchema }).array() });
const setResZ = setReqZ;
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

export type RetrieveMultipleParams = RetrieveRequest;

const filterParamsZ = retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape);
type FilterParams = query.RequestInput<typeof filterParamsZ>;
const requestParamsZ = filter.requestInputZ(retrieveRequestZ, filterParamsZ);

const retrieveMultiParamsZ = z.union([query.keysRequestZ(keyZ), requestParamsZ]);

const singleRetrieveParamsZ = z
  .strictObject({ key: keyZ })
  .transform(({ key }): RetrieveRequest => ({ where: { key: { eq: key } } }));

const retrieveParamsZ = z.union([singleRetrieveParamsZ, requestParamsZ]);

export type SingleRetrieveParams = z.input<typeof singleRetrieveParamsZ>;
type OneParams = query.OneInput<typeof retrieveMultiParamsZ>;

const isOneParams = (params: object): params is SingleRetrieveParams | OneParams =>
  query.addressesOne(params);
export type RetrieveParams = SingleRetrieveParams | RetrieveMultipleParams;

const retrieveResponseZ = <DetailsSchema extends z.ZodType = z.ZodNever>(
  detailsSchema?: DetailsSchema,
) =>
  z.object({
    statuses: statusZ({ details: detailsSchema })
      .array()
      .default(() => []),
  });

const ownerOf = (s: Status): string | null =>
  s.owner == null ? null : resource.idToString(s.owner);

const OWNED_FETCH_DEBOUNCE = TimeSpan.milliseconds(10);

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Status,
  Status,
  SingleRetrieveParams
> {
  readonly type: string = "status";
  readonly store: query.Table<Key, Status>;
  private readonly cfg: ClientConfig;
  private readonly owners: query.LookupIndex<Key, Status, string>;
  private readonly labelEdits: labeling.Edits;
  private readonly writeHandlers = new Set<
    (status: Status, origin: WriteOrigin) => void
  >();
  private readonly ownedFetches = new scheduler.Batcher<resource.ID[], Status[]>({
    interval: OWNED_FETCH_DEBOUNCE,
    exec: async (requests) =>
      await this.store.track(async (since) => {
        const owners = requests.flatMap(({ req }) => req);
        const statuses = await this.execRetrieve({ where: { owners } });
        this.store.ingest(statuses, { since });
        requests.forEach(({ req, resolve }) => {
          const wanted = new Set(resource.idToString(req));
          resolve(statuses.filter((s) => wanted.has(ownerOf(s) ?? "")));
        });
      }),
  });

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const owners = new query.LookupIndex<Key, Status, string>(ownerOf);
    const store = cache.createTable<Key, Status>({
      name: "statuses",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [
        query.createSetListener(SET_CHANNEL_NAME, statusZ()),
        query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ),
      ],
      indexes: [owners],
    });
    super(cache, {
      name: "status",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (status, req) => matches(LINES, status, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    this.owners = owners;
    this.labelEdits = new labeling.Edits({
      store,
      cache,
      send: async (key, { added, removed }) =>
        await this.dispatch(key, [
          // An after key that no entry has puts the entry last, in the order of added.
          ...added.map((value) => insert({ path: ["labels"], value, after: value })),
          ...removed.map((k) => remove({ path: ["labels"], key: k })),
        ]),
    });
    cache.listen({
      channel: SET_CHANNEL_NAME,
      records: store.name,
      schema: statusZ(),
      onChange: (written) =>
        written.forEach((status) =>
          this.writeHandlers.forEach((h) => h(status, CORE_WRITE)),
        ),
    });
  }

  override async retrieve<DetailsSchema extends z.ZodType>(
    params: (SingleRetrieveParams | OneParams) & { detailsSchema?: DetailsSchema },
  ): Promise<Status<DetailsSchema>>;
  override async retrieve(
    params: Key | SingleRetrieveParams | OneParams,
  ): Promise<Status>;
  override async retrieve(
    params: Key[] | query.RequestInput<typeof retrieveMultiParamsZ>,
  ): Promise<Status[]>;
  override async retrieve<DetailsSchema extends z.ZodType = z.ZodNever>(
    rawParams:
      | Key
      | Key[]
      | ((RetrieveParams | OneParams | FilterParams) & {
          detailsSchema?: DetailsSchema;
        }),
  ): Promise<Status<DetailsSchema> | Status<DetailsSchema>[]> {
    if (Array.isArray(rawParams))
      return (await super.retrieve(rawParams)) as Status<DetailsSchema>[];
    const params = typeof rawParams === "string" ? { key: rawParams } : rawParams;
    const { detailsSchema, ...rest } = params;
    const isSingle = isOneParams(rest);
    // Schema-parametrized retrieves validate details for one caller; their
    // results are not shared through the cache.
    if (detailsSchema != null) {
      const request = query.dropOne(rest);
      const statuses = await this.execRetrieve(request, detailsSchema);
      util.checkForMultipleOrNoResults(
        "status",
        retrieveParamsZ.parse(request),
        statuses,
        isSingle,
      );
      return isSingle ? statuses[0] : statuses;
    }
    if (isSingle) return (await super.retrieve(rest)) as Status<DetailsSchema>;
    return (await super.retrieve(rest)) as Status<DetailsSchema>[];
  }

  /**
   * Writes statuses to the Core. The Core writes an owned status to the status its
   * owner holds, whatever key it carries. A create stores the labels a status carries,
   * and an update keeps the stored labels: change them with {@link editLabels}.
   * @returns each status as the Core stores it.
   */
  async set<DetailsSchema extends z.ZodType>(
    status: New<DetailsSchema>,
    opts?: SetOptions & { detailsSchema?: DetailsSchema },
  ): Promise<Status<DetailsSchema>>;
  async set(status: New, opts?: SetOptions): Promise<Status>;
  async set(statuses: New[], opts?: SetOptions): Promise<Status[]>;
  async set(statuses: New | New[], opts?: SetOptions): Promise<Status | Status[]>;
  async set<DetailsSchema extends z.ZodType = z.ZodNever>(
    statuses: New<DetailsSchema> | New<DetailsSchema>[],
    opts: SetOptions & { detailsSchema?: DetailsSchema } = {},
  ): Promise<Status<DetailsSchema> | Status<DetailsSchema>[]> {
    const isMany = Array.isArray(statuses);
    const { endpoint, payload, apply } = this.setRequest(statuses, opts);
    const created = await query.optimistic({
      rollbacks: [apply()],
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.store.track(async (since) => {
          const res = await this.cfg.unary.send(
            endpoint,
            payload,
            setReqZ(opts.detailsSchema),
            setResZ(opts.detailsSchema),
          );
          const created = res.statuses as Status<DetailsSchema>[];
          this.store.set(created, { since });
          return created;
        }),
    });
    return isMany ? created : created[0];
  }

  /**
   * Builds a request that writes statuses, as set does. Its cache write holds each
   * status whose stored form the client can predict.
   */
  setRequest<DetailsSchema extends z.ZodType = z.ZodNever>(
    statuses: New<DetailsSchema> | New<DetailsSchema>[],
    opts: { detailsSchema?: DetailsSchema } = {},
  ): batch.Request<z.input<ReturnType<typeof setReqZ<DetailsSchema>>>> & {
    apply: () => destructor.Destructor;
  } {
    // Filling the schema defaults up front gives every status a key, so the cache can
    // hold it before the Core answers. Status keys are UUIDs, not the short id that the
    // schema default makes.
    const schema = statusZ<DetailsSchema>({ details: opts.detailsSchema });
    const parsed = array.toArray(statuses).map(
      (status) =>
        schema.parse({
          ...status,
          key: status.key ?? uuid.create(),
        }) as Status<DetailsSchema>,
    );
    const predicted = parsed.map((status) => this.predict(status));
    const sent = predicted.map((status, i) => status ?? parsed[i]);
    return {
      endpoint: "/status/set",
      payload: {
        statuses: sent as z.input<
          ReturnType<typeof setReqZ<DetailsSchema>>
        >["statuses"],
      },
      apply: () => this.store.set(predicted.filter((status) => status != null)),
    };
  }

  /**
   * Applies path actions to the status with the key in one transaction. The Core
   * accepts actions on the name and labels of a status.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.cfg.unary.send(
      "/status/dispatch",
      { key, dispatchKey: uuid.create(), actions: array.toArray(actions) },
      dispatchReqZ,
      dispatchResZ,
    );
  }

  async rename(key: Key, name: string, opts: query.WriteOptions = {}): Promise<void> {
    await query.optimistic({
      rollbacks: [query.partialUpdate(this.store, key, { name })],
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.store.track(async (since) => {
          await this.dispatch(key, set({ path: ["name"], value: name }));
          query.partialUpdate(this.store, key, { name }, { since });
        }),
    });
  }

  /**
   * Adds and removes labels on the status in one dispatch. The labels it holds that the
   * edit does not name stay in place. The edits of one status reach the Core in the
   * order they were made, and the cache shows each one until the Core holds it.
   * @throws the error of the dispatch, after the edit leaves the cache.
   */
  async editLabels(
    key: Key,
    { added = [], removed = [] }: EditLabelsParams,
    opts: query.WriteOptions = {},
  ): Promise<void> {
    if (added.length === 0 && removed.length === 0) return;
    await this.labelEdits.edit(key, { added, removed }, opts.onOptimistic);
  }

  /** Builds a request that makes the labels the only labels of the status. */
  setLabelsRequest(
    key: Key,
    labels: label.Key[],
  ): batch.Request<z.input<typeof dispatchReqZ>> {
    return {
      endpoint: "/status/dispatch",
      payload: {
        key,
        dispatchKey: uuid.create(),
        actions: [set({ path: ["labels"], value: labels })],
      },
      apply: () => this.relabel(key, () => labels),
    };
  }

  private relabel(
    key: Key,
    update: (labels: label.Key[]) => label.Key[],
  ): destructor.Destructor {
    return this.store.set(key, (p) =>
      p == null ? undefined : { ...p, labels: update(p.labels) },
    );
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send("/status/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /** Subscribes to every status set delivered to the cache. */
  onSet(handler: (status: Status) => void): destructor.Destructor {
    return util.onSet(this.store, (value) => handler(value));
  }

  /**
   * Subscribes to each status write that the Core streams to this client, from any
   * writer, and to each {@link setLocal} status. Unlike {@link onSet}, it skips a
   * status that reaches the cache another way, such as through a retrieve. The origin
   * that the handler gets tells a {@link setLocal} status from a write of the Core.
   */
  onWrite(
    handler: (status: Status, origin: WriteOrigin) => void,
  ): destructor.Destructor {
    this.writeHandlers.add(handler);
    return () => this.writeHandlers.delete(handler);
  }

  /**
   * Sets a status that this client makes and the Core never holds, such as a stand-in
   * reply to a command. The status reaches the cache and the {@link onWrite} handlers.
   */
  setLocal(status: Status): void {
    this.store.set(status);
    this.writeHandlers.forEach((h) => h(status, LOCAL_WRITE));
  }

  /** Subscribes to every status delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  /**
   * Fetches the statuses that the resources own into the cache. Calls made in the same
   * few milliseconds share one request.
   * @returns the statuses the resources own.
   */
  async retrieveOwned(owners: resource.ID[]): Promise<Status[]> {
    return await this.ownedFetches.enqueue(owners);
  }

  /**
   * @returns the cached status that the resource owns, or undefined when the cache
   * holds none.
   */
  ownedBy(owner: resource.ID): Status | undefined {
    return this.owners.get(resource.idToString(owner))[0];
  }

  /**
   * Keeps the status of each held record in the table from the cache's trim.
   * @param owner - Returns the resource that owns the status of a record, or undefined
   * when the record has no known owner.
   */
  holdOwned<K extends record.Key>(
    table: { held: () => Iterable<K> },
    owner: (key: K) => resource.ID | undefined,
  ): void {
    this.store.hold({
      held: () =>
        [...table.held()].flatMap((key) => {
          const id = owner(key);
          return id == null ? [] : (this.ownedBy(id)?.key ?? []);
        }),
    });
  }

  /**
   * @returns the keys of the owners of the given type whose status the event sets or
   * deletes, or null when it touches none. An evicted status names no owner.
   */
  ownerKeys(
    event: query.TableEvent<Key, Status>,
    type: resource.Type,
  ): string[] | null {
    const changed =
      event.variant === "set"
        ? event.value
        : this.store.getTombstone(event.key)?.corpse;
    if (changed?.owner == null || changed.owner.type !== type) return null;
    return [changed.owner.key];
  }

  /**
   * @returns the status as the Core will store it, or null when the status has an
   * owner and the cache does not hold the key of the status the owner holds.
   */
  private predict<D extends z.ZodType>(status: Status<D>): Status<D> | null {
    let { key } = status;
    if (status.owner != null) {
      const held = this.ownedBy(status.owner);
      if (held == null) return null;
      key = held.key;
    }
    const prev = this.store.get(key);
    return {
      ...status,
      key,
      labels: prev?.labels ?? status.labels,
      owner: status.owner ?? prev?.owner,
    };
  }

  private async execRetrieve<DetailsSchema extends z.ZodType = z.ZodNever>(
    params: RetrieveParams | OneParams | FilterParams,
    detailsSchema?: DetailsSchema,
  ): Promise<Status<DetailsSchema>[]> {
    const res = await this.cfg.unary.send(
      "/status/retrieve",
      params,
      retrieveParamsZ,
      retrieveResponseZ<DetailsSchema>(detailsSchema),
    );
    return res.statuses as Status<DetailsSchema>[];
  }
}

export interface SetOptions extends query.WriteOptions {}

export interface EditLabelsParams {
  added?: label.Key[];
  removed?: label.Key[];
}

/** Where a status that reaches the {@link Client.onWrite} handlers comes from. */
export interface WriteOrigin {
  /** Whether this client set the status with {@link Client.setLocal}. */
  local: boolean;
}

const CORE_WRITE: WriteOrigin = { local: false };

const LOCAL_WRITE: WriteOrigin = { local: true };
