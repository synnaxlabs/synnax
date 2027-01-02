// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { FileTransport, UnaryClient, UploadBody } from "@synnaxlabs/freighter";
import { array, binary, type destructor, zip, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { NotFoundError, sizeChecked } from "@/errors";
import { imex } from "@/imex";
import { createOf, reduceAll } from "@/project/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/project/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type Project,
  projectZ,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/project/types.gen";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/project/where.gen";
import { query } from "@/query";
import { util } from "@/util";

export const ACTION_CHANNEL_NAME = "sy_project_action_set";
export const DELETE_CHANNEL_NAME = "sy_project_delete";

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);
export type RetrieveMultipleParams = query.RequestInput<typeof retrieveMultiParamsZ>;

// The key has no default, so a project with no key does not take a random one.
const keyedProjectZ = projectZ.extend({ key: keyZ });

/** Zod schema for {@link Lookup}. */
export const lookupZ = z.union([z.string(), keyedProjectZ]);

/**
 * A project as a caller names it: its key, its name, or the project. A string in the
 * format of a key is a key, and any other string is a name.
 */
export type Lookup = z.input<typeof lookupZ>;

const createReqZ = z.object({
  projects: projectZ.array(),
  dispatchKey: z.string(),
  renameIfTaken: z.boolean().optional(),
});
const deleteReqZ = z.object({ keys: keyZ.array() });
const exportReqZ = z.object({ key: keyZ, encoding: imex.encodingZ });

/** The import request params. */
const importParamsZ = z
  .object({
    filename: z.string().min(1).optional(),
    fileName: z.string().min(1).optional(),
    renameIfTaken: z.boolean().optional(),
  })
  .refine(({ filename, fileName }) => filename != null || fileName != null, {
    error: "required",
    path: ["filename"],
  })
  .transform(({ filename, fileName, ...rest }) => ({
    ...rest,
    filename: filename ?? fileName,
  }));

const createResZ = z.object({ projects: projectZ.array() });
const importResZ = z.object({ project: projectZ });
const emptyResZ = z.object({});

/** Options for a project import call. */
export type ImportOptions = query.NameOptions &
  (
    | {
        /**
         * The name of the uploaded archive or picked directory. Its extension-stripped
         * form names the project when the bundle carries no name.
         */
        filename: string;
        fileName?: never;
      }
    | {
        /** @deprecated Use `filename`. The next minor release removes it. */
        fileName: string;
        filename?: never;
      }
  );

/** A project as a zip archive. */
export interface Export {
  /** The bytes of the archive. */
  stream: ReadableStream<Uint8Array>;
  /**
   * The links that the files leave out, since no path names the record of each, such as
   * a tab with a range. An import gets none of them.
   */
  unnamed: imex.UnnamedLink[];
}

export interface ClientConfig {
  unary: UnaryClient;
  file: FileTransport;
  cache: query.Cache;
}

export class Client extends query.Retriever<typeof retrieveMultiParamsZ, Key, Project> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Project>;
  private readonly dispatcher: actions.Controller<Key, Project, Action>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, Project>({
      name: "projects",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a project reaches the client as actions.
    const dispatcher = new actions.Controller<Key, Project, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(cfg.unary, "/project/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    super(cache, {
      name: "project",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (project, req) => matches(project, req.where),
        serverComputed: (req) => serverComputed(req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
  }

  async create(project: New, opts?: query.CreateOptions<Project[]>): Promise<Project>;
  async create(
    projects: New[],
    opts?: query.CreateOptions<Project[]>,
  ): Promise<Project[]>;
  async create(
    projects: New | New[],
    opts: query.CreateOptions<Project[]> = {},
  ): Promise<Project | Project[]> {
    const isMany = Array.isArray(projects);
    const optimistic = array
      .toArray(projects)
      .map((p) => zod.parse(projectZ, p, { label: "project" }));
    const rollbacks = [this.store.set(optimistic)];
    // The create holds the dispatch queues before its first await, so a dispatch sent
    // right after it waits for it.
    const res = await this.dispatcher.create(
      optimistic.map(({ key }) => key),
      async (dispatchKey) =>
        await query.optimistic({
          rollbacks,
          onOptimistic: () => opts.onOptimistic?.(optimistic),
          commit: async () =>
            await this.cfg.unary.send(
              "/project/create",
              { projects: optimistic, dispatchKey, renameIfTaken: opts.renameIfTaken },
              createReqZ,
              createResZ,
            ),
        }),
    );
    this.store.set(res.projects);
    return isMany ? res.projects : res.projects[0];
  }

  /**
   * @returns the key of the project that lookup names. A key returns as it is, with no
   * check that a project has it.
   * @throws {ValidationError} if lookup is a project with no key.
   * @throws {NotFoundError} if no project has the name.
   */
  async lookUpKey(lookup: Lookup): Promise<Key> {
    if (typeof lookup === "object")
      return zod.parse(keyZ, util.keyOf("project", lookup), { label: "project key" });
    if (keyZ.safeParse(lookup).success) return lookup;
    const found = await this.retrieve({ where: { name: { eq: lookup } } });
    if (found.length === 0) throw new NotFoundError(`project ${lookup} not found`);
    return found[0].key;
  }

  /**
   * @returns whether the client holds the project with the key. False does not mean
   * that the Core has no such project.
   */
  isCached(key: Key): boolean {
    return this.store.has(key);
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Applies the actions to the cached project until the Core echoes them, and sends
   * them to the Core to apply in one transaction. Actions hold the snake_case form that
   * the Core stores. A refused send drops the actions from the cached project.
   * @throws {Error} if the cached project cannot hold an action, before any send.
   * @throws {ValidationError} if the project cannot hold an action.
   * @throws {NotFoundError} if the project does not exist.
   */
  async dispatch(key: Key, actions: Action | Action[]): Promise<void> {
    await this.dispatcher.send(key, array.toArray(actions));
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    await query.optimisticDelete({
      table: this.store,
      keys,
      onOptimistic: opts.onOptimistic,
      commit: async (keys) =>
        await this.cfg.unary.send("/project/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /**
   * Exports the project as a zip archive with one JSON file per record, in a folder per
   * type. It also holds each global item that the project uses. Two exports of a
   * project that did not change give the same bytes.
   * @param options - the export options, including the serialization the files are
   * written in.
   */
  async export(key: Key, options: imex.Options): Promise<Export> {
    const body = await this.cfg.file.download(
      "/project/export",
      { key, encoding: options.encoding },
      exportReqZ,
      { encoding: "JSON" },
    );
    const { files, unnamed } = binary.JSON_CODEC.decode(
      await new Response(body).arrayBuffer(),
      imex.exportedFilesZ,
    );
    const encoder = new TextEncoder();
    const sources = Object.keys(files)
      .toSorted()
      .map((path) => ({ path, read: async () => encoder.encode(files[path]) }));
    return { stream: zip.create(sources, { compressed: true }), unnamed };
  }

  /**
   * Imports a zip archive that `export` or an older Console wrote. The Core creates a
   * new project and imports every file in a single transaction, so a failure leaves
   * nothing behind. The project uses each global item that the Core already has, and
   * gets its own copy of the others. It makes no device: `client.tree.applyCopy` does.
   * A status lists each device left out, and each link that the Core has no match for.
   *
   * An archive from v0.62 or older names each channel by key, and a newer one does so
   * for a channel that its exporter could not see. The Core keeps a key only when it
   * had that channel in v0.62, leaves out each other link, and stores a status that
   * lists them all.
   *
   * @param data - the archive as zip bytes.
   * @param options - the import options, including the source file's name.
   * @returns the created project.
   * @throws {TooLargeError} if the client, the Core or a proxy refuses the file
   * because of its size.
   * @throws {ValidationError} if the archive is no export of a project, if a file
   * cannot be imported, or if a file names a channel that the Core does not have.
   */
  async import(data: UploadBody, options: ImportOptions): Promise<Project> {
    const res = await sizeChecked(
      async () =>
        await this.cfg.file.upload(
          "/project/import",
          data,
          { encoding: "ZIP", params: options, paramsSchema: importParamsZ },
          importResZ,
        ),
      "file",
    );
    this.store.set(res.project);
    return res.project;
  }

  /** Subscribes to every project delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private async execRetrieve(req: RetrieveRequest): Promise<query.Answer<Project>> {
    const res = await this.cfg.unary.send(
      "/project/retrieve",
      req,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.projects, seq: res.seq };
  }
}
