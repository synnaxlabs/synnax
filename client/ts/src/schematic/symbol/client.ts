// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient, UploadBody } from "@synnaxlabs/freighter";
import { array, destructor } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { sizeChecked } from "@/errors";
import { group } from "@/group";
import { imex } from "@/imex";
import { project } from "@/project";
import { query } from "@/query";
import { createOf, reduceAll } from "@/schematic/symbol/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/schematic/symbol/actions.gen";
import {
  type Builtin,
  builtinZ,
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Symbol,
  symbolZ,
  TYPE_RESOURCE_ID,
} from "@/schematic/symbol/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/schematic/symbol/where.gen";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_schematic_symbol_action_set";
export const DELETE_CHANNEL_NAME = "sy_schematic_symbol_delete";

const LINES: Lines = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

const createReqZ = z.object({
  symbols: symbolZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const deleteReqZ = z.object({ keys: keyZ.array() });

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

/** Names one symbol. */
export type RetrieveSingleParams = {
  key: Key;
  /**
   * Fills `uses` with the schematics that use the symbol and that the caller can read.
   */
  includeUses?: boolean;
};
export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;

const createResZ = z.object({ symbols: symbolZ.array() });
const emptyZ = z.object({});
const exportGroupReqZ = z.object({ key: group.keyZ, encoding: imex.encodingZ });
const importGroupResZ = z.object({ group: group.groupZ });
const deleteGroupReqZ = z.object({ key: group.keyZ });
const retrieveLinesResZ = z.object({ lines: builtinZ.array() });
const retrieveBuiltinsResZ = z.object({ builtins: builtinZ.array() });

/** A symbol to create. Its group places it; with no group it sits in none. */
export interface CreateParams extends New {}

export interface CreateMultipleParams {
  symbols: New[];
}

export interface ClientConfig {
  unary: UnaryClient;
  file: FileTransport;
  cache: query.Cache;
  groupStore: query.Table<group.Key, group.Group>;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Symbol,
  Symbol,
  RetrieveSingleParams,
  RetrieveSingleParams
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Symbol>;
  private readonly dispatcher: actions.Controller<Key, Symbol, Action>;
  /** Builds requests that move symbols between groups. */
  readonly setGroupRequest: group.MoveRequest<Key>;
  readonly setGroup: group.SetGroup<Key>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Symbol>({
      name: "symbols",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const uses = new query.Uses<Key, Symbol, RetrieveRequest>({
      name: "schematic symbol",
      cache,
      table: store,
      key: keyZ,
      retrieve: async (req) => await this.execRetrieve(req),
      request: (key) => ({ where: { key }, includeUses: true }),
      type: TYPE_RESOURCE_ID.type,
    });
    // Every write to a symbol reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Symbol, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(
        cfg.unary,
        "/schematic/symbol/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "schematic symbol",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await uses.fetch(req),
        // A matching symbol whose uses the client does not hold fetches the query
        // again.
        matches: (sym, req) => uses.match(sym, req, matches(LINES, sym, req.where)),
        serverComputed: (req) => serverComputed(LINES, req.where),
        triggers: [uses.trigger],
      },
      compose: (record, q) => uses.compose(record, q),
      single: uses.single,
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
    this.setGroupRequest = group.createMoveRequest((key, acts) =>
      dispatcher.request("/schematic/symbol/dispatch", key, acts, dispatchResZ),
    );
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
  }

  async create(options: CreateParams, opts?: query.NameOptions): Promise<Symbol>;
  async create(
    options: CreateMultipleParams,
    opts?: query.NameOptions,
  ): Promise<Symbol[]>;
  async create(
    options: CreateParams | CreateMultipleParams,
    opts: query.NameOptions = {},
  ): Promise<Symbol | Symbol[]> {
    const isMany = "symbols" in options;
    // Parsed once so the create holds the keys it generated.
    const symbols = symbolZ.array().parse(isMany ? options.symbols : [options]);
    const res = await this.dispatcher.create(
      symbols.map(({ key }) => key),
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/schematic/symbol/create",
          { symbols, dispatchKey, renameIfTaken: opts.renameIfTaken },
          createReqZ,
          createResZ,
        ),
      ({ symbols }) => symbols,
    );
    return isMany ? res.symbols : res.symbols[0];
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached symbol until the Core echoes them, and sends them
   * to the Core to apply in one transaction. Actions hold the snake_case form that the
   * Core stores. A refused send drops the actions from the cached symbol.
   * @throws {Error} if the cached symbol cannot hold an action, before any send.
   * @throws {ValidationError} if the symbol cannot hold an action.
   * @throws {NotFoundError} if the symbol does not exist.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    await query.optimisticWrite({
      tables: [this.store],
      write: () => this.store.delete(keysArr),
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/schematic/symbol/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyZ,
        ),
    });
  }

  /**
   * Exports every symbol in the group as a bundle: a zip archive holding one JSON file
   * per symbol beside a manifest.json naming the group. Two symbols that take the same
   * filename keep distinct names through a numeric suffix, and children that are not
   * symbols are skipped. The caller pipes the stream wherever it likes without the
   * client buffering the whole archive.
   * @param options - the export options, including the serialization member files are
   * written in.
   * @returns the bundle as a stream of zip bytes.
   */
  async exportGroup(
    key: group.Key,
    options: imex.Options,
  ): Promise<ReadableStream<Uint8Array>> {
    return await this.cfg.file.download(
      "/schematic/symbol/group/export",
      { key, encoding: options.encoding },
      exportGroupReqZ,
      { encoding: "ZIP" },
    );
  }

  /**
   * Imports a symbol group bundle: a zip archive holding one JSON envelope per symbol
   * beside a manifest.json naming the group. The Core creates a fresh top-level symbol
   * group and imports every member in a single transaction, so a failure leaves nothing
   * behind.
   * @returns the created group.
   * @throws {TooLargeError} if the client, the Core or a proxy refuses the file
   * because of its size.
   * @throws {ValidationError} if the manifest is missing, malformed, or of another
   * bundle kind, if two member names collide, or if a member is not a symbol.
   */
  async importGroup(data: UploadBody): Promise<group.Group> {
    const { groupStore } = this.cfg;
    return await groupStore.track(async (since) => {
      const { group } = await sizeChecked(
        async () =>
          await this.cfg.file.upload(
            "/schematic/symbol/group/import",
            data,
            { encoding: "ZIP" },
            importGroupResZ,
          ),
        "file",
      );
      groupStore.set(group, { since });
      return group;
    });
  }

  /**
   * Deletes the group and every symbol in it. The Core removes both in a single
   * transaction, so a failure leaves the group and its symbols untouched.
   */
  async deleteGroup(key: group.Key, opts: query.WriteOptions = {}): Promise<void> {
    const memberKeys = this.store.get((s) => s.group === key).map((s) => s.key);
    await query.optimisticWrite({
      tables: [this.store, this.cfg.groupStore],
      write: () => {
        const rollbacks = [
          this.store.delete(memberKeys),
          this.cfg.groupStore.delete(key),
        ];
        return () => destructor.unwind(...rollbacks);
      },
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/schematic/symbol/group/delete",
          { key },
          deleteGroupReqZ,
          emptyZ,
        ),
    });
  }

  private async execRetrieve(req: RetrieveRequest): Promise<query.Answer<Symbol>> {
    const res = await this.cfg.unary.send(
      "/schematic/symbol/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.symbols, seq: res.seq };
  }

  /**
   * Returns the symbols that the Core ships, with their states and commands. Pluto
   * holds their drawings.
   */
  async retrieveBuiltins(): Promise<Builtin[]> {
    const res = await this.cfg.unary.send(
      "/schematic/symbol/retrieve-builtins",
      {},
      emptyZ,
      retrieveBuiltinsResZ,
    );
    return res.builtins;
  }

  /** Returns the schematic line kinds that the Core ships and the states they read. */
  async retrieveLines(): Promise<Builtin[]> {
    const res = await this.cfg.unary.send(
      "/schematic/symbol/retrieve-builtins",
      {},
      emptyZ,
      retrieveLinesResZ,
    );
    return res.lines;
  }
}
