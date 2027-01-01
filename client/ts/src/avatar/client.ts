// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { binary } from "@synnaxlabs/x";
import * as z from "zod";

import { type Avatar, avatarZ, baseZ, keyZ } from "@/avatar/types.gen";
import { query } from "@/query";
import { resource } from "@/resource";
import { user } from "@/user";

const SET_CHANNEL_NAME = "sy_avatar_set";
const DELETE_CHANNEL_NAME = "sy_avatar_delete";

const SET_ENDPOINT = "/avatar/set";
const REMOVE_ENDPOINT = "/avatar/remove";
const RESET_ENDPOINT = "/avatar/reset";
const RETRIEVE_ENDPOINT = "/avatar/retrieve";

export interface UserParams {
  /** The user whose avatar to change. Defaults to the caller. */
  user?: user.Key;
}

export type RetrieveParams = {
  /** The users whose avatars to read. */
  users: user.Key[];
};

const setReqZ = z.object({
  subject: resource.idZ.optional(),
  image: binary.bytesZ,
});
const resetReqZ = z.object({ subject: resource.idZ.optional() });
const removeReqZ = z.object({ subject: resource.idZ.optional() });
const retrieveReqZ = z.object({ subjects: resource.idZ.array().optional() });
const retrieveResZ = z.object({ avatars: avatarZ.array().default(() => []) });
const emptyResZ = z.object({});

/**
 * What the client knows about one subject, keyed by its resource ID. A subject with no
 * avatar has an entry too, so a user list asks the Core about it once.
 */
interface Entry {
  key: string;
  avatar?: Avatar;
}

const subjectOf = (key?: user.Key): resource.ID | undefined =>
  key == null ? undefined : user.resourceID(key);

const entryKeys = (users: user.Key[]): string[] =>
  resource.idToString(user.resourceID(users));

export interface ClientConfig {
  unary: UnaryClient;
  cache: query.Cache;
  /** Returns the subject the client logged in as, once logged in. */
  caller: () => resource.ID | undefined;
}

/** Uploads, removes, resets, and reads the pictures of users. */
export class Client {
  private readonly cfg: ClientConfig;
  private readonly table: query.Table<string, Entry>;
  private readonly space: query.Retrieves<RetrieveParams, Avatar[]>;

  constructor(cfg: ClientConfig) {
    this.cfg = cfg;
    const table = cfg.cache.createTable<string, Entry>({
      name: "avatars",
      fetch: async (keys) => await this.fetch(keys),
      listen: [
        // The Core announces the subject without the picture, so only a client that
        // read the avatar downloads the new one.
        query.createFetchListener(
          SET_CHANNEL_NAME,
          baseZ.transform(({ subject }) => resource.idToString(subject)),
        ),
        createDeleteListener(),
      ],
    });
    this.table = table;
    this.space = cfg.cache.queries<RetrieveParams, Avatar[], string, Entry>({
      name: "avatar",
      table,
      fetch: async ({ users }) => {
        const keys = entryKeys(users);
        await table.retrieve(keys, { refresh: true });
        return keys;
      },
      compose: (entries) => entries.flatMap(({ avatar }) => avatar ?? []),
      keysOf: ({ users }) => entryKeys(users),
      matches: ({ key }, { users }) => entryKeys(users).includes(key),
    });
  }

  /**
   * Gives the caller a picture, or another user when the caller may create and update
   * that user. The Core stores the largest centered square of it as a small JPEG.
   * @param image - The bytes of a JPEG, PNG, GIF, or WebP file, of at most about 3 MB.
   * @throws {ValidationError} if the Core cannot use the image, or the user does not
   * exist.
   * @throws {AccessDeniedError} if the caller may not change the user's avatar.
   */
  async set(
    image: Uint8Array<ArrayBuffer>,
    { user: key }: UserParams = {},
  ): Promise<void> {
    const subject = subjectOf(key);
    await this.cfg.unary.send(SET_ENDPOINT, { subject, image }, setReqZ, emptyResZ);
    await this.refresh(subject);
  }

  /**
   * Takes the picture of the caller away, or of another user when the caller may create
   * and update that user. The Console then shows the user's initials.
   * @throws {ValidationError} if the user does not exist.
   * @throws {AccessDeniedError} if the caller may not change the user's avatar.
   */
  async remove({ user: key }: UserParams = {}): Promise<void> {
    const subject = subjectOf(key);
    await this.cfg.unary.send(REMOVE_ENDPOINT, { subject }, removeReqZ, emptyResZ);
    await this.refresh(subject);
  }

  /**
   * Deletes the avatar of the caller, or of another user when the caller may delete
   * that user. The user's next login through a provider then copies the provider's
   * picture. Does nothing for a user with no avatar.
   * @throws {AccessDeniedError} if the caller may not change the user's avatar.
   */
  async reset({ user: key }: UserParams = {}): Promise<void> {
    const subject = subjectOf(key);
    await this.cfg.unary.send(RESET_ENDPOINT, { subject }, resetReqZ, emptyResZ);
    await this.refresh(subject);
  }

  /**
   * Reads the caller's avatar by default, or those of the given users. Leaves out a
   * user with no avatar.
   * @throws {AccessDeniedError} if the caller may not retrieve one of the users.
   */
  async retrieve(params?: RetrieveParams): Promise<Avatar[]> {
    if (params != null) return await this.space.retrieve(params);
    return await this.send();
  }

  /**
   * Returns the live avatars of the given users. They stay current while a handler is
   * subscribed.
   */
  watch(params: RetrieveParams): query.Live<Avatar[]> {
    return this.space.watch(params);
  }

  /** Reads a changed avatar again when the client holds it, so later reads show it. */
  private async refresh(subject = this.cfg.caller()): Promise<void> {
    if (subject == null) return;
    const key = resource.idToString(subject);
    if (!this.table.has(key)) return;
    try {
      await this.table.retrieve([key], { refresh: true });
    } catch {
      // The Core already stored the change, so a failed read must not fail it. The
      // table retries in the background and reports a failure that lasts.
      this.table.refetch([key]);
    }
  }

  private async fetch(keys: string[]): Promise<Entry[]> {
    const avatars = await this.send(keys.map((key) => resource.parseID(key)));
    const bySubject = new Map(avatars.map((a) => [resource.idToString(a.subject), a]));
    return keys.map((key) => ({ key, avatar: bySubject.get(key) }));
  }

  private async send(subjects?: resource.ID[]): Promise<Avatar[]> {
    const res = await this.cfg.unary.send(
      RETRIEVE_ENDPOINT,
      { subjects },
      retrieveReqZ,
      retrieveResZ,
    );
    return res.avatars;
  }
}

/** The Core announces a deleted avatar by its own key, which only the entry knows. */
const createDeleteListener = (): query.ListenerSpec<string, Entry> => ({
  bind: (table): query.Listener<typeof keyZ> => ({
    channel: DELETE_CHANNEL_NAME,
    records: table.name,
    schema: keyZ,
    onChange: (changed) => {
      const deleted = new Set(changed);
      const users = table.get(
        ({ avatar }) => avatar != null && deleted.has(avatar.key),
      );
      for (const { key } of users) table.mirrorSet(key, { key });
    },
  }),
});
