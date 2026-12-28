// Copyright 2026 Synnax Labs, Inc.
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
  binary,
  caseconv,
  type destructor,
  errors,
  uuid,
  zod,
} from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import type { batch } from "@/batch";
import { PathError, ValidationError } from "@/errors";
import { createOf, encode, reduceAll } from "@/icd/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/icd/actions.gen";
import {
  type ICD,
  icdZ,
  type ImportFormat,
  importFormatZ,
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  TYPE_RESOURCE_ID,
} from "@/icd/types.gen";
import {
  compareCursors,
  cursor,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/icd/where.gen";
import { project } from "@/project";
import { query } from "@/query";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_icd_action_set";
export const DELETE_CHANNEL_NAME = "sy_icd_delete";

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
]);
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;
/** Names one ICD. */
export type RetrieveSingleParams = {
  key: Key;
  /** Fills `uses` with the tasks that use the ICD and that the caller can read. */
  includeUses?: boolean;
};

const createReqZ = z.object({
  icds: icdZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ icds: icdZ.array() });
const checkReqZ = z.object({ icd: icdZ });
const checkResZ = z.object({ problems: errors.payloadZ.array() });

const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const importReqZ = z.object({
  key: keyZ,
  name: z.string(),
  format: importFormatZ,
  data: z.string(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const importResZ = z.object({ icd: icdZ });

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  ICD,
  ICD,
  RetrieveSingleParams,
  RetrieveSingleParams
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, ICD>;
  private readonly dispatcher: actions.Controller<Key, ICD, Action>;
  private readonly uses: query.Uses<Key, ICD, RetrieveRequest>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, ICD>({
      name: "ICDs",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const uses = new query.Uses<Key, ICD, RetrieveRequest>({
      name: "icd",
      cache,
      table: store,
      key: keyZ,
      retrieve: async (req) => await this.execRetrieve(req),
      request: (key) => ({ where: { key }, includeUses: true }),
      type: TYPE_RESOURCE_ID.type,
    });
    // Every write to an ICD reaches the client as actions.
    const dispatcher = new actions.Controller<Key, ICD, Action>({
      store,
      ...actions.cacheHooks(cache),
      send: actions.sender(cfg.unary, "/icd/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      encode,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "icd",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await uses.fetch(req),
        // A matching ICD whose uses the client does not hold fetches the query again.
        matches: (icd, req) =>
          uses.match(icd, req, matches(project.MEMBER_LINES, icd, req.where)),
        serverComputed: (req) => serverComputed(project.MEMBER_LINES, req.where),
        triggers: [uses.trigger],
      },
      compose: (record, q) => uses.compose(record, q),
      single: uses.single,
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
    this.uses = uses;
  }

  /**
   * Creates the given ICDs. The Core gives keys to messages and fields that have none.
   * @throws {ValidationError} if an ICD with the same key exists, or if an ICD or one
   * of its messages has a bad shape.
   */
  async create(icd: New, opts?: query.CreateOptions<ICD[]>): Promise<ICD>;
  async create(icds: New[], opts?: query.CreateOptions<ICD[]>): Promise<ICD[]>;
  async create(
    icds: New | New[],
    opts: query.CreateOptions<ICD[]> = {},
  ): Promise<ICD | ICD[]> {
    const isMany = Array.isArray(icds);
    const optimistic = array
      .toArray(icds)
      .map((i) => zod.parse(icdZ, i, { label: "icd" }));
    const keys = optimistic.map(({ key }) => key);
    const res = await query.optimistic({
      // The uses land first, so a query that asks for them lists each new ICD.
      rollbacks: [this.uses.created(keys), this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          keys,
          async (dispatchKey) =>
            await this.cfg.unary.send(
              "/icd/create",
              { icds: optimistic, dispatchKey, renameIfTaken: opts.renameIfTaken },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.icds);
    return isMany ? res.icds : res.icds[0];
  }

  /**
   * Builds a request that creates the ICDs, as create does, for `client.batch.send`. A
   * batch that holds it and dispatch requests creates and changes the ICDs in one
   * transaction. Its cache write holds the ICDs.
   * @throws {ValidationError} if an ICD has a bad shape.
   */
  createRequest(
    icds: New | New[],
    { renameIfTaken }: query.NameOptions = {},
  ): batch.Request<z.infer<typeof createReqZ>> {
    const parsed = array.toArray(icds).map((i) => zod.parse(icdZ, i, { label: "icd" }));
    const keys = parsed.map(({ key }) => key);
    const req = this.dispatcher.createRequest("/icd/create", keys, (dispatchKey) => ({
      icds: parsed,
      dispatchKey,
      renameIfTaken,
    }));
    return {
      ...req,
      apply: () => {
        // The uses land first, so a query that asks for them lists each new ICD.
        const unuse = this.uses.created(keys);
        const unset = this.store.set(parsed);
        const untrack = req.apply();
        return () => {
          untrack();
          unset();
          unuse();
        };
      },
      applyResponse: (res) => {
        req.applyResponse(res);
        this.store.set(zod.parse(createResZ, res, { label: "create response" }).icds);
      },
    };
  }

  /**
   * Builds a request that applies actions to the cached ICD, as dispatch does, for
   * `client.batch.send`. Paths and values take the camelCase form of the cached ICD. No
   * undo entry records the actions.
   * @throws {NotCachedError} if the ICD is not cached.
   */
  dispatchRequest(
    key: Key,
    acts: Action | Action[],
  ): batch.Request<actions.DispatchPayload<Key, Action>> {
    return this.dispatcher.request(
      "/icd/dispatch",
      key,
      this.dispatcher.encode(key, array.toArray(acts)),
      dispatchResZ,
    );
  }

  /**
   * Checks an ICD for problems, such as two fields that use the same bits. The Core
   * stores an ICD that has problems.
   * @returns Every problem in the ICD as an error at the path of the bad value, or an
   * empty array when it has none. Each path is camel case, such as ["messages", "0",
   * "payload", "fields", "1", "bitLength"]. An ICD that breaks a rule of its schema
   * returns only those problems, as the Core cannot read it.
   */
  async check(icd: New): Promise<PathError[]> {
    const parsed = icdZ.safeParse(icd);
    if (!parsed.success)
      return parsed.error.issues.map(
        (issue) =>
          new PathError(
            issue.path.map(String),
            new ValidationError(zod.issueMessage(issue)),
          ),
      );
    const res = await this.cfg.unary.send(
      "/icd/check",
      { icd: parsed.data },
      checkReqZ,
      checkResZ,
    );
    return res.problems.map((payload) => {
      const { path, error } = PathError.decode(payload);
      return new PathError(
        caseconv.snakeToCamelPath(path, { schema: icdZ }).path,
        error,
      );
    });
  }

  /**
   * Imports the messages of an interface control document into an ICD.
   * @param target - Either the key of an existing ICD, whose messages the import
   * replaces, or `{ name }`, which creates an ICD with that name to hold the messages.
   * In an existing ICD, messages and fields that match by name keep their keys. A
   * document that fails to import creates no ICD.
   * @param data - The raw bytes of the document.
   * @param format - The file format of the document.
   * @param opts - Whether a new ICD whose name is taken gets a free one.
   * @returns The ICD as the Core stored it.
   * @throws {ValidationError} if the format is unknown, the document is invalid, or the
   * name is empty.
   */
  async import(
    target: Key | { name: string },
    data: Uint8Array,
    format: ImportFormat,
    opts: query.NameOptions = {},
  ): Promise<ICD> {
    if (typeof target !== "string" && target.name === "")
      throw new ValidationError("name is required");
    const { key, name } =
      typeof target === "string"
        ? { key: target, name: "" }
        : { key: uuid.create(), name: target.name };
    const res = await this.dispatcher.create(
      [key],
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/icd/import",
          {
            key,
            name,
            format,
            data: binary.encodeBase64(data),
            dispatchKey,
            renameIfTaken: opts.renameIfTaken,
          },
          importReqZ,
          importResZ,
        ),
    );
    this.store.set([res.icd]);
    return res.icd;
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  /**
   * Applies actions to the cached ICD and sends them to the Core. Paths and values take
   * the camelCase form of the cached ICD.
   * @throws {NotCachedError} if the ICD is not cached, before any change.
   * @throws {Error} if the ICD cannot hold an action, before any send.
   * @throws {Error} if the send fails, after the cached ICD drops the actions.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions));
  }

  /**
   * Stages actions that commit atomically as one dispatch.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction(key: Key): actions.Transaction<Action> {
    return this.dispatcher.transaction(key);
  }

  /** Deletes the ICDs with the given keys. */
  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send("/icd/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /** Subscribes to every ICD delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private async execRetrieve(req: RetrieveRequest): Promise<query.Answer<ICD>> {
    const res = await this.cfg.unary.send(
      "/icd/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.icds, seq: res.seq };
  }
}
