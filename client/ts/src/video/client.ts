// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type destructor, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { group } from "@/group";
import { project } from "@/project";
import { query } from "@/query";
import { util } from "@/util";
import { createOf, reduceAll } from "@/video/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/video/actions.gen";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type Video,
  videoZ,
} from "@/video/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/video/where.gen";

export const SET_CHANNEL_NAME = "sy_video_set";
export const DELETE_CHANNEL_NAME = "sy_video_delete";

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
  videos: videoZ.array(),
  renameIfTaken: z.boolean().optional(),
});
const createResZ = z.object({ videos: videoZ.array() });

const emptyResZ = z.object({});

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
}

export class Client extends actions.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Video,
  Action
> {
  private readonly cfg: ClientConfig;
  private readonly store: query.Table<Key, Video>;
  /**
   * Builds requests that move video views between groups. A move into a group of
   * another project also moves the view into that project.
   */
  readonly setGroupRequest: group.MoveRequest<Key>;
  readonly setGroup: group.SetGroup<Key>;
  /** Builds requests that move video views out of their group and into a project. */
  readonly setProjectRequest: project.MoveRequest<Key>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    // Dispatch mutates documents server-side, so fetched copies never clobber
    // a doc holding locally replayed edits: the table hydrates if-absent.
    const store = cache.createTable<Key, Video>({
      name: "videos",
      hydrate: "if-absent",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const dispatcher = new actions.Controller<Key, Video, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      reduce: reduceAll,
      send: actions.sender(cfg.unary, "/video/dispatch", dispatchReqZ, dispatchResZ),
      createOf,
    });
    cache.listen(dispatcher.listener(SET_CHANNEL_NAME, scopedActionZ));
    super(cache, dispatcher, {
      name: "video",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (video, req) => matches(LINES, video, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
    });
    this.cfg = cfg;
    this.store = store;
    const build: group.EntryBuilder<Key> = (key, acts) =>
      dispatcher.request("/video/dispatch", key, acts, dispatchResZ);
    this.setGroupRequest = group.createMoveRequest(build);
    this.setGroup = group.createSetGroup(cfg.unary, this.setGroupRequest);
    this.setProjectRequest = project.createMoveRequest(build);
  }

  async create(video: New, opts?: query.CreateOptions<Video[]>): Promise<Video>;
  async create(videos: New[], opts?: query.CreateOptions<Video[]>): Promise<Video[]>;
  async create(
    videos: New | New[],
    opts: query.CreateOptions<Video[]> = {},
  ): Promise<Video | Video[]> {
    const isMany = Array.isArray(videos);
    const optimistic = array
      .toArray(videos)
      .map((v) => zod.parse(videoZ, v, { label: "video" }));
    const res = await query.optimistic({
      rollbacks: [this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          optimistic.map(({ key }) => key),
          async (dispatchKey) =>
            await this.cfg.unary.send(
              "/video/create",
              { dispatchKey, videos: optimistic, renameIfTaken: opts.renameIfTaken },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.videos);
    return isMany ? res.videos : res.videos[0];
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
        await this.cfg.unary.send("/video/delete", { keys }, deleteReqZ, emptyResZ),
    });
  }

  /** Subscribes to every video view delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  private async execRetrieve(params: RetrieveRequest): Promise<query.Answer<Video>> {
    const res = await this.cfg.unary.send(
      "/video/retrieve",
      params,
      retrieveRequestZ,
      retrieveResponseZ,
    );
    return { records: res.videos, seq: res.seq };
  }
}
