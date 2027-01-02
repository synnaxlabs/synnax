// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, type patch } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { group } from "@/group";
import { project } from "@/project";
import { query } from "@/query";
import type { resource } from "@/resource";
import type { status } from "@/status";
import { util } from "@/util";

/** Key is the key of a resource that owns a status. */
export type Key = string;

/**
 * Stored is the part of a resource that the cache holds: every field but its status,
 * which the status table holds.
 */
export interface Stored {
  key: Key;
  status?: undefined;
}

/** Config holds the dependencies of a client. */
export interface Config {
  unary: UnaryClient;
  cache: query.Cache;
  statuses: status.Client;
}

/** Request is the output of the request schema of a client. */
type Request = query.Params & { includeStatus?: boolean };

/**
 * RequestZ is the schema that reads keys, or a request in either of its two forms. The
 * declaration of each client names it, so it does not write out what it infers.
 */
export interface RequestZ<R extends z.ZodType, FilterOut, FilterIn> extends z.ZodType<
  ReturnType<typeof query.keysRequest<Key>> | z.output<R> | FilterOut,
  Key[] | z.input<R> | FilterIn
> {}

/**
 * @returns the schemas that read the retrieve params of a resource that owns a status:
 * the schemas of {@link util.createStatusRetrieveSchemas}, and multiZ, which reads keys
 * or a request.
 * @param fields - Builds the schema of the filter fields that a request may hold at its
 * top from the members of request but where.
 */
export const createSchemas = <
  R extends z.ZodObject<z.ZodRawShape & { where: z.ZodType }>,
  FilterOut,
  FilterIn,
>(
  key: z.ZodType<Key, Key>,
  request: R & z.ZodType<z.output<R>, z.input<R>>,
  fields: (members: Omit<R["shape"], "where">) => z.ZodType<FilterOut, FilterIn>,
): Schemas<RequestZ<R, FilterOut, FilterIn>> => {
  const shape: R["shape"] = request.shape;
  const { where: _, ...members } = shape;
  const { requestParamsZ, ...schemas } = util.createStatusRetrieveSchemas({
    key,
    request,
    filter: fields(members),
  });
  return { ...schemas, multiZ: z.union([query.keysRequestZ(key), requestParamsZ]) };
};

/** Schemas are the schemas that {@link createSchemas} returns. */
export interface Schemas<Z extends z.ZodType> {
  retrieveParamsZ: z.ZodType;
  singleQueryZ: z.ZodType<
    util.SingleStatusParams<Key>,
    util.SingleStatusParams<Key> | Key
  >;
  multiZ: Z;
}

/** strip drops the status of a resource. */
const strip = <S extends Stored>({
  status: _,
  ...record
}: S & { status?: unknown }): S => record as S;

/** The typed lines of a Where of a resource that has a group and a project. */
const MEMBER_LINES = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

/**
 * Filters holds the generated filter functions of a resource that has a group and a
 * project.
 */
export interface Filters<R, W, C, O> {
  cursor: (record: R, order?: O) => C;
  compareCursors: (a: C, b: C, order?: O) => number;
  matches: (lines: typeof MEMBER_LINES, record: R, where?: W) => boolean;
  serverComputed: (lines: typeof MEMBER_LINES, where?: W) => boolean;
}

/**
 * @returns the request functions of {@link Spec} for a resource that has a group and a
 * project. They check the group and project lines of a where.
 */
export const grouped = <R, W, C, O>(filters: Filters<R, W, C, O>) => ({
  list: { cursor: filters.cursor, compare: filters.compareCursors },
  matches: (record: R, req: { where?: W }) =>
    filters.matches(MEMBER_LINES, record, req.where),
  serverComputed: (req: { where?: W }) =>
    filters.serverComputed(MEMBER_LINES, req.where),
});

/**
 * Spec describes one resource type that owns a status: its names, routes, and the
 * schemas and functions that Oracle generates for it.
 */
export interface Spec<
  Z extends z.ZodType<Request>,
  S extends Stored,
  St extends status.Status,
  A extends { type: string },
  P extends string,
> {
  /** type is the resource type, such as "serial_port". */
  type: resource.Type;
  /** name names the queries in the cache, such as "serial.port". */
  name: string;
  /** table names the tables in the cache, such as "serial ports". */
  table: string;
  /** prose names the type in errors, such as "serial port". */
  prose: string;
  /** path is the prefix of the routes, such as "/serial/port". */
  path: string;
  /** records is the field that holds the resources in a request, such as "ports". */
  records: P;
  /** action and delete are the channels that the Core writes changes to. */
  channels: { action: string; delete: string };
  keyZ: z.ZodType<Key, Key>;
  recordZ: z.ZodType<S & { status?: St }>;
  statusZ: z.ZodType<St>;
  retrieveResponseZ: z.ZodType<{ seq: number } & Record<P, (S & { status?: St })[]>>;
  resourceID: (key: Key) => resource.ID;
  /** request holds the generated filter functions of the resource. */
  request: Pick<
    query.RetrieverParams<Z, Key, S, S & { status?: St }>["request"],
    "list" | "matches" | "serverComputed"
  >;
  /**
   * createUnkeyed is true when the create route takes no dispatch key, so the create
   * does not wait for its echo.
   */
  createUnkeyed?: boolean;
  /** listFields are the top-level fields that a list can read. */
  listFields: readonly string[];
  actions: {
    dispatchReqZ: z.ZodType<{ key: Key; dispatchKey: string; actions: A[] }>;
    dispatchResZ: z.ZodType<{ actions: A[] }>;
    scopedActionZ: z.ZodType<actions.Frame<Key, A>>;
    reduceAll: actions.Reducer<S, A>;
    createOf: (action: A) => (S & { status?: St }) | undefined;
  };
}

/**
 * Client creates, retrieves, dispatches actions to, and deletes the resources of one
 * type that owns a status. The status table is the single home of statuses, so the
 * cache holds each resource without its status and composes the status back in on a
 * read that asks for it.
 */
export class Client<
  Z extends z.ZodType<Request>,
  S extends Stored,
  St extends status.Status,
  A extends { type: string },
  New,
  P extends string,
> extends query.Retriever<
  Z,
  Key,
  S,
  S & { status?: St },
  util.SingleStatusParams<Key>,
  util.SingleStatusParams<Key>
> {
  private readonly cfg: Config;
  private readonly spec: Spec<Z, S, St, A, P>;
  private readonly retrieveParamsZ: z.ZodType;
  private readonly store: query.Table<Key, S>;
  private readonly dispatcher: actions.Controller<Key, S, A>;
  /** send sends a dispatch to the Core, past the controller. */
  protected readonly send: actions.SendDispatch<Key, A>;

  constructor(cfg: Config, schemas: Schemas<Z>, spec: Spec<Z, S, St, A, P>) {
    const { cache, statuses } = cfg;
    const { name, keyZ } = spec;
    const affectedKeys = (event: query.TableEvent<status.Key, status.Status>) =>
      statuses.ownerKeys(event, spec.type);
    const store = cache.createTable<Key, S>({
      name: spec.table,
      fetch: async (keys) =>
        (
          await this.fetchThrough({ ...query.keysRequest(keys), includeStatus: true })
        ).map(strip),
      listen: [query.createDeleteListener(spec.channels.delete, keyZ)],
    });
    const send = actions.sender(
      cfg.unary,
      `${spec.path}/dispatch`,
      spec.actions.dispatchReqZ,
      spec.actions.dispatchResZ,
    );
    // Every write to a resource reaches the client as actions.
    const dispatcher = new actions.Controller<Key, S, A>({
      store,
      listed: (action) => actions.changesField(action, spec.listFields),
      ...actions.cacheHooks(cache),
      send,
      reduce: spec.actions.reduceAll,
      createOf: (action) => {
        const created = spec.actions.createOf(action);
        return created == null ? undefined : strip(created);
      },
    });
    cache.listen(dispatcher.listener(spec.channels.action, spec.actions.scopedActionZ));
    const composed = cache.derive<Key, S, S & { status?: St }>({
      name: spec.table,
      source: store,
      compose: (record) => this.compose(record, true),
      triggers: [query.deriveTrigger(statuses.store, affectedKeys)],
    });
    statuses.holdOwned(store, spec.resourceID);
    const single = cache.queries<
      util.SingleStatusParams<Key>,
      S & { status?: St },
      Key,
      S & { status?: St }
    >({
      name,
      table: composed,
      fetch: async (q) => [
        (await util.retrieveSingleWithStatus(this.store, spec.prose, q)).key,
      ],
      compose: (records, q) =>
        q.includeStatus === true ? records[0] : strip(records[0]),
      keyOf: (q) => q.key,
      // The stream and status-free fetches cache resources with no status.
      covers: (d, q) => q.includeStatus !== true || d.status != null,
      single: true,
    });
    super(cache, {
      name,
      table: store,
      request: {
        ...spec.request,
        schema: schemas.multiZ,
        fetch: async (req) => (await this.fetchThrough(req)).map(strip),
        serverFields: util.SERVER_FIELDS,
        triggers: [
          query.trigger(
            statuses.store,
            (event, q: z.output<Z>) =>
              q.includeStatus === true ? affectedKeys(event) : null,
            { contentOnly: true },
          ),
        ],
      },
      compose: (record: S, q: unknown) =>
        this.compose(record, util.includesStatusZ.safeParse(q).success),
      single: { schema: schemas.singleQueryZ, space: single },
    });
    this.cfg = cfg;
    this.spec = spec;
    this.retrieveParamsZ = schemas.retrieveParamsZ;
    this.store = store;
    this.dispatcher = dispatcher;
    this.send = send;
  }

  /**
   * Creates the resources. The doc of each client names the status, if any, that the
   * Core gives a new resource, and the checks of the Core.
   * @throws {Error} if a resource does not parse, before any send.
   * @throws {ValidationError} if the Core refuses a resource.
   */
  async create(record: New, opts?: query.CreateOptions): Promise<S & { status?: St }>;
  async create(
    records: New[],
    opts?: query.CreateOptions,
  ): Promise<(S & { status?: St })[]>;
  async create(
    records: New | New[],
    opts: query.CreateOptions = {},
  ): Promise<(S & { status?: St }) | (S & { status?: St })[]> {
    const { spec } = this;
    const isSingle = !Array.isArray(records);
    const normalized = array.toArray(records).map((r) => spec.recordZ.parse(r));
    const created = await this.createParsed(normalized, normalized, spec.recordZ, opts);
    return isSingle ? created[0] : created;
  }

  /**
   * Creates the parsed resources, and sends inputs, read by inputZ, as the resources
   * of the create request. A client whose create route takes more than each resource
   * sends inputs that hold it.
   */
  protected async createParsed<I>(
    records: (S & { status?: St })[],
    inputs: I[],
    inputZ: z.ZodType<I>,
    opts: query.CreateOptions,
  ): Promise<(S & { status?: St })[]> {
    const { spec } = this;
    const rollbacks = [this.store.set(records.map(strip))];
    // The Core leaves the status out of the reply and streams it.
    const commit = async (dispatchKey?: string) =>
      (
        await query.optimistic({
          rollbacks,
          onOptimistic: opts.onOptimistic,
          commit: async () =>
            await this.cfg.unary.send(
              `${spec.path}/create`,
              {
                [spec.records]: inputs,
                dispatchKey,
                renameIfTaken: opts.renameIfTaken,
              },
              z.object({
                [spec.records]: inputZ.array(),
                dispatchKey: z.string().optional(),
                renameIfTaken: z.boolean().optional(),
              }),
              z.object({ [spec.records]: spec.recordZ.array() }),
            ),
        })
      )[spec.records];
    if (spec.createUnkeyed !== true)
      return await this.dispatcher.create(
        records.map(({ key }) => key),
        commit,
        (created) => created.map(strip),
      );
    return await this.store.track(async (since) => {
      const created = await commit();
      this.store.set(created.map(strip), { since });
      return created;
    });
  }

  /**
   * Applies the actions to the cached resource until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Paths and values take the snake_case
   * form that the Core stores.
   * @throws {Error} if the cached resource cannot hold an action, before any send.
   * @throws {NotFoundError} if the resource does not exist.
   * @throws {ValidationError} if an action fails or the result is invalid.
   */
  async dispatch(key: Key, actions: A | A[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /**
   * Builds the batch entry that dispatches the actions to the resource. The entry
   * applies the actions to the cached resource until the Core echoes them.
   */
  protected dispatchRequest<B extends A>(key: Key, actions: B[]) {
    return this.dispatcher.request(
      `${this.spec.path}/dispatch`,
      key,
      actions,
      this.spec.actions.dispatchResZ,
    );
  }

  /**
   * Deletes the resources with their statuses, and the records that the Core deletes
   * with them. The doc of each client names those records.
   */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send(
          `${this.spec.path}/delete`,
          { keys },
          z.object({ keys: this.spec.keyZ.array() }),
          z.object({}),
        ),
    });
  }

  /**
   * Asks the Core to give the resource under key the hardware of the one under
   * replacement and to delete the replacement, then caches the result. The replacement
   * stays in the cache until the Core answers, since a replace can wait for tasks to
   * stop.
   */
  protected async replaceRequest(key: Key, replacement: Key): Promise<void> {
    const { keyZ, path } = this.spec;
    await this.cfg.unary.send(
      `${path}/replace`,
      { key, replacement },
      z.object({ key: keyZ, replacement: keyZ }),
      z.object({}),
    );
    await this.cacheReplaced(key, replacement);
  }

  /**
   * Caches the answer of a replace: the resource under replacement is gone, and the one
   * under key has its hardware.
   */
  protected async cacheReplaced(key: Key, replacement: Key): Promise<void> {
    this.store.delete([replacement]);
    await this.fetchThrough({ ...query.keysRequest([key]), includeStatus: true });
  }

  /**
   * Subscribes to every resource set delivered to the cache, with where the set came
   * from and whether the resource is new to the cache. Statuses excluded.
   */
  onSet(
    handler: (record: S, origin: query.SetOrigin, added: boolean) => void,
  ): destructor.Destructor {
    return util.onSet(this.store, handler);
  }

  /** Subscribes to every resource delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private compose(cached: S, includeStatus: boolean): S & { status?: St } {
    if (!includeStatus) return cached;
    const parsed = this.spec.statusZ.safeParse(
      this.cfg.statuses.ownedBy(this.spec.resourceID(cached.key)),
    );
    return parsed.success ? { ...cached, status: parsed.data } : cached;
  }

  private async fetchThrough(req: unknown): Promise<(S & { status?: St })[]> {
    const { spec } = this;
    return await util.fetchWithStatuses(
      { store: this.store, statuses: this.cfg.statuses.store, strip },
      async () => {
        const res = await this.cfg.unary.send(
          `${spec.path}/retrieve`,
          req,
          this.retrieveParamsZ,
          spec.retrieveResponseZ,
        );
        return { records: res[spec.records], seq: res.seq };
      },
    );
  }
}

/** GroupedClient is a {@link Client} of resources that sit in groups under a rack. */
export class GroupedClient<
  Z extends z.ZodType<Request>,
  S extends Stored,
  St extends status.Status,
  A extends { type: string },
  New,
  P extends string,
> extends Client<Z, S, St, A | patch.Action, New, P> {
  /**
   * Builds requests that move records between groups. The group must sit under the
   * rack of each one.
   */
  readonly setGroupRequest: group.MoveRequest<Key> = group.createMoveRequest(
    (key, acts) => this.dispatchRequest(key, acts),
  );
  readonly setGroup: group.SetGroup<Key>;

  constructor(
    cfg: Config,
    schemas: Schemas<Z>,
    spec: Spec<Z, S, St, A | patch.Action, P>,
  ) {
    super(cfg, schemas, spec);
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
  }
}
