// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { setFolder } from "@/arc/actions.gen";
import { createOf, reduceAll } from "@/arc/folder/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/arc/folder/actions.gen";
import {
  type Folder,
  folderZ,
  type Key,
  keyZ,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/arc/folder/types.gen";
import { LINES } from "@/arc/folder/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/arc/folder/where.gen";
import type { Arc, Key as ArcKey } from "@/arc/types.gen";
import type { batch } from "@/batch";
import { NotFoundError } from "@/errors";
import { project } from "@/project";
import { query } from "@/query";
import type { resource } from "@/resource";

export const ACTION_CHANNEL_NAME = "sy_arc_folder_action_set";
export const DELETE_CHANNEL_NAME = "sy_arc_folder_delete";

const createReqZ = z.object({
  folders: z.array(
    z.object({
      key: keyZ.optional(),
      handle: z.string().optional(),
      name: z.string(),
      parent: keyZ,
      project: project.keyZ.optional(),
    }),
  ),
});
const createResZ = z.object({ folders: folderZ.array() });
const deleteReqZ = z.object({ keys: z.array(keyZ) });
const emptyResZ = z.object({});

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  retrieveRequestZ,
  retrieveInputZ(retrieveRequestZ.omit({ where: true }).shape),
]);

export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

export interface CreateParams {
  /** parent is the key of the folder to create the new folder in. */
  parent: Key;
  /** key is the key of the new folder. The Core generates one when absent. */
  key?: Key;
  /**
   * handle names the new folder in an import path. The Core makes one from the name
   * when absent.
   */
  handle?: string;
  /** name is the name of the new folder. */
  name: string;
  /**
   * project is the project that holds the new folder. When parent is not the root,
   * the new folder takes the project of parent instead.
   */
  project?: project.Key;
}

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  /** arcs holds the cached Arcs, whose folder a move changes. */
  arcs: query.Table<ArcKey, Arc>;
  batch: batch.Client;
}

/** Client retrieves, creates, renames, deletes, and moves the folders of Arcs. */
export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Folder> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Folder>;
  private readonly dispatcher: actions.Controller<Key, Folder, Action>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Folder>({
      name: "Arc folders",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a folder reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Folder, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(
        cfg.unary,
        "/arc/folder/dispatch",
        dispatchReqZ,
        dispatchResZ,
      ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "Arc folder",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (d, req) => matches(LINES, d, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  /** Retrieves the folder that holds every other folder and Arc. */
  async retrieveRoot(): Promise<Folder> {
    const [root] = await this.retrieve({ nested: false });
    return root;
  }

  /**
   * Retrieves every folder above the folders that is not one of them, each once.
   * The chain ends at the root.
   * @throws {NotFoundError} if a folder or one above it does not exist.
   */
  async retrieveAncestors(keys: Key | Key[]): Promise<Folder[]> {
    await this.store.track(async (since) => {
      const { records, seq } = await this.execRetrieve({});
      this.store.ingest(records, { since, seq });
    });
    const ancestors = this.getCachedAncestors(keys);
    if (ancestors != null) return ancestors;
    const listed = array.toArray(keys).join(", ");
    throw new NotFoundError(`Arc folder ${listed} or one above it not found`);
  }

  /**
   * Returns every cached folder above the folders that is not one of them, each
   * once, or undefined when a folder on the chain is not cached.
   */
  getCachedAncestors(keys: Key | Key[]): Folder[] | undefined {
    const starts = array.toArray(keys);
    const visited = new Set<Key>(starts);
    const ancestors: Folder[] = [];
    for (const key of starts) {
      const start = this.store.get(key);
      if (start == null) return undefined;
      let { parent } = start;
      while (parent != null && !visited.has(parent)) {
        const d = this.store.get(parent);
        if (d == null) return undefined;
        visited.add(d.key);
        ancestors.push(d);
        parent = d.parent;
      }
    }
    return ancestors;
  }

  /**
   * Calls the handler with the cached ancestors of the folders after each change to
   * a cached folder, since a rename or a move of any folder can change them.
   */
  onAncestorsChange(
    keys: Key | Key[],
    handler: query.ChangeHandler<Folder[]>,
  ): destructor.Destructor {
    return this.store.subscribe(() => handler(this.getCachedAncestors(keys)));
  }

  /**
   * Builds a request that creates a folder in the folder parent. A request with a
   * key writes the folder to the cache.
   */
  createRequest({
    parent,
    key,
    handle,
    name,
    project,
  }: CreateParams): batch.Request<z.infer<typeof createReqZ>> {
    const payload = { folders: [{ key, handle, name, parent, project }] };
    if (key == null) return { endpoint: "/arc/folder/create", payload };
    return {
      endpoint: "/arc/folder/create",
      payload,
      table: this.store,
      apply: () => this.store.set({ key, handle: handle ?? "", name, parent, project }),
    };
  }

  /**
   * Creates a folder in the folder parent. A create with a key writes the
   * folder to the cache first, and removes it if the Core rejects the create.
   * @throws {ValidationError} if another entry of parent has the name or the handle.
   */
  async create(params: CreateParams): Promise<Folder> {
    const { endpoint, payload, apply } = this.createRequest(params);
    return await query.optimistic({
      rollbacks: apply == null ? [] : [apply()],
      commit: async () =>
        await this.store.track(async (since) => {
          const {
            folders: [folder],
          } = await this.cfg.unary.send(endpoint, payload, createReqZ, createResZ);
          this.store.set(folder, { since });
          return folder;
        }),
    });
  }

  /**
   * Changes the name of the folder with key. Its handle, which import paths hold,
   * stays.
   * @throws {ValidationError} if another entry of its parent has the name.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached folder until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Actions hold the snake_case form that
   * the Core stores. A refused send drops the actions from the cached folder.
   * @throws {Error} if the cached folder cannot hold an action, before any send.
   * @throws {ValidationError} if the folder cannot hold an action.
   * @throws {NotFoundError} if the folder does not exist.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  /** Deletes the empty folders with keys. */
  async delete(keys: Key | Key[]): Promise<void> {
    const payload = { keys: array.toArray(keys) };
    await query.trackWrites([this.store], async (rewrite) => {
      await this.cfg.unary.send("/arc/folder/delete", payload, deleteReqZ, emptyResZ);
      rewrite(() => this.store.delete(payload.keys));
    });
  }

  /**
   * Builds the requests that move Arcs and folders into the folder to. Their
   * cache writes move the cached ones.
   */
  moveRequests(to: resource.ID, ...children: resource.ID[]): batch.Request[] {
    return children.map(({ type, key }) =>
      type === "arc"
        ? {
            endpoint: "/arc/dispatch",
            payload: { key, actions: [setFolder({ folder: to.key })] },
            table: this.cfg.arcs,
            apply: () => query.partialUpdate(this.cfg.arcs, key, { folder: to.key }),
          }
        : {
            endpoint: "/arc/folder/dispatch",
            payload: { key, actions: [set({ path: ["parent"], value: to.key })] },
            table: this.store,
            apply: () => query.partialUpdate(this.store, key, { parent: to.key }),
          },
    );
  }

  /**
   * Moves Arcs and folders into the folder to in one transaction.
   * @throws {ValidationError} if the folder would hold two entries with one name or
   *   one handle.
   */
  async move(to: resource.ID, ...children: resource.ID[]): Promise<void> {
    await this.cfg.batch.send(this.moveRequests(to, ...children));
  }

  private async execRetrieve(
    req: z.input<typeof retrieveRequestZ>,
  ): Promise<query.Answer<Folder>> {
    const res = await this.cfg.unary.send(
      "/arc/folder/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.folders, seq: res.seq };
  }
}
