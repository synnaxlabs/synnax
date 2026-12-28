// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { group } from "@/group";
import { project } from "@/project";
import { query } from "@/query";
import { compact, createOf, encode, kindOf, reduceAll } from "@/schematic/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/schematic/actions.gen";
import type { ElementConfig } from "@/schematic/element";
import { symbol } from "@/schematic/symbol";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Schematic,
  schematicZ,
} from "@/schematic/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/schematic/where.gen";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_schematic_set";
export const DELETE_CHANNEL_NAME = "sy_schematic_delete";

const deleteReqZ = z.object({ keys: keyZ.array() });

const LINES: Lines = { ...group.MEMBER_LINES, ...project.MEMBER_LINES };

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);

export type RetrieveParams = RetrieveSingleParams | RetrieveMultipleParams;
export type RetrieveSingleParams = { key: Key };
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

const createReqZ = z.object({
  dispatchKey: z.string(),
  schematics: schematicZ.array(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ schematics: schematicZ.array() });

const emptyResZ = z.object({});

export interface ClientConfig {
  unary: UnaryClient;
  file: FileTransport;
  cache: query.Cache;
  groupStore: query.Table<group.Key, group.Group>;
}

export class Client extends actions.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Schematic,
  Action
> {
  readonly symbols: symbol.Client;
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Schematic>;
  /**
   * Builds requests that move schematics between groups. A move into a group of another
   * project also moves the schematic into that project.
   */
  readonly setGroupRequest: group.MoveRequest<Key>;
  readonly setGroup: group.SetGroup<Key>;
  /** Builds requests that move schematics out of their group and into a project. */
  readonly setProjectRequest: project.MoveRequest<Key>;
  private readonly configs = new WeakMap<Schematic, Record<string, ElementConfig>>();
  private readonly names = new WeakMap<Schematic, ReadonlyMap<string, string>>();

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    // Dispatch mutates documents server-side, so fetched copies never clobber
    // a doc holding locally replayed edits: the table hydrates if-absent.
    const store = cache.createTable<Key, Schematic>({
      name: "schematics",
      hydrate: "if-absent",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const dispatcher = new actions.Controller<Key, Schematic, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      reduce: reduceAll,
      send: actions.sender(
        cfg.unary,
        "/schematic/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      encode,
      kindOf,
      compact,
      createOf,
    });
    cache.listen(dispatcher.listener(SET_CHANNEL_NAME, scopedActionZ));
    super(cache, dispatcher, {
      name: "schematic",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (schematic, req) => matches(LINES, schematic, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.symbols = new symbol.Client(cfg);
    this.store = store;
    const build: group.EntryBuilder<Key> = (key, acts) =>
      dispatcher.request("/schematic/dispatch", key, acts, dispatchResZ);
    this.setGroupRequest = group.createMoveRequest(build);
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
    this.setProjectRequest = project.createMoveRequest(build);
  }

  /**
   * @returns the config of every node and edge of the schematic, by element key. Calls
   * with the same schematic object return the same record.
   */
  configsOf(schematic: Schematic): Record<string, ElementConfig> {
    let configs = this.configs.get(schematic);
    if (configs == null) {
      configs = {};
      for (const n of schematic.nodes) configs[n.key] = n.config;
      for (const e of schematic.edges) configs[e.key] = e.config;
      this.configs.set(schematic, configs);
    }
    return configs;
  }

  /**
   * @returns the name of every node and edge of the schematic, by element key. Calls
   * with the same schematic object return the same map.
   */
  namesOf(schematic: Schematic): ReadonlyMap<string, string> {
    let names = this.names.get(schematic);
    if (names == null) {
      const byKey = new Map<string, string>();
      for (const n of schematic.nodes) byKey.set(n.key, n.name);
      for (const e of schematic.edges) byKey.set(e.key, e.name);
      names = byKey;
      this.names.set(schematic, names);
    }
    return names;
  }

  async create(
    schematic: New,
    opts?: query.CreateOptions<Schematic[]>,
  ): Promise<Schematic>;
  async create(
    schematics: New[],
    opts?: query.CreateOptions<Schematic[]>,
  ): Promise<Schematic[]>;
  async create(
    schematics: New | New[],
    opts: query.CreateOptions<Schematic[]> = {},
  ): Promise<Schematic | Schematic[]> {
    const isMany = Array.isArray(schematics);
    const optimistic = array
      .toArray(schematics)
      .map((s) => zod.parse(schematicZ, s, { label: "schematic" }));
    const res = await query.optimistic({
      rollbacks: [this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          optimistic.map(({ key }) => key),
          async (dispatchKey) =>
            await this.cfg.unary.send(
              "/schematic/create",
              {
                dispatchKey,
                schematics: optimistic,
                renameIfTaken: opts.renameIfTaken,
              },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.schematics);
    return isMany ? res.schematics : res.schematics[0];
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send("/schematic/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /** Subscribes to every schematic delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private async execRetrieve(
    params: RetrieveRequest,
  ): Promise<query.Answer<Schematic>> {
    const res = await this.cfg.unary.send(
      "/schematic/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.schematics, seq: res.seq };
  }
}
