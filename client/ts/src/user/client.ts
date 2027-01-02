// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { array, type observe, zod } from "@synnaxlabs/x";
import * as z from "zod";

import type { role } from "@/access/role";
import { actions } from "@/actions";
import type { auth } from "@/auth";
import { password } from "@/auth/password";
import type { batch } from "@/batch";
import type { connection } from "@/connection";
import { MultipleFoundError, NotFoundError } from "@/errors";
import { query } from "@/query";
import { resource } from "@/resource";
import { createOf, reduceAll } from "@/user/actions";
import {
  type Action,
  dispatchReqZ,
  dispatchResZ,
  scopedActionZ,
  set,
} from "@/user/actions.gen";
import { Current } from "@/user/current";
import {
  type Key,
  keyZ,
  type New,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
  type User,
  userZ,
} from "@/user/types.gen";
import {
  compareCursors,
  cursor,
  type Lines,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
} from "@/user/where.gen";
import { util } from "@/util";

const retrieveMultiParamsZ = z.union([
  query.keysRequestZ(keyZ),
  util.requestInputZ(retrieveRequestZ, retrieveInputZ),
]);

const keyRetrieveRequestZ = z
  .object({ key: keyZ })
  .transform(({ key }): RetrieveRequest => ({ where: { key: { eq: key } } }));

export type KeyRetrieveRequest = z.input<typeof keyRetrieveRequestZ>;

const retrieveParamsZ = z.union([keyRetrieveRequestZ, retrieveRequestZ]);

export type RetrieveParams = KeyRetrieveRequest | RetrieveRequest;

const createReqZ = z.object({ users: userZ.array(), dispatchKey: z.string() });
const createResZ = z.object({ users: userZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const deleteResZ = z.object({});

const LINES: Lines = {
  roles: (u, roles) => roles.includes(u.role),
};

export const ACTION_CHANNEL_NAME = "sy_user_action_set";
export const DELETE_CHANNEL_NAME = "sy_user_delete";

type SingleParams = KeyRetrieveRequest;

const singleParamsZ = z.union([
  z.strictObject({ key: keyZ }),
  keyZ.transform((key) => ({ key })),
]);

export interface ClientConfig {
  unary: UnaryClient;
  /** Finds and renames user passwords. */
  auth: auth.Client;
  cache: query.Cache;
  batch: batch.Client;
  connection: connection.Client;
  /** Carries the user after each login, and undefined when the credentials change. */
  identity: observe.Observable<User | undefined>;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  User,
  User,
  SingleParams,
  SingleParams
> {
  /** The signed-in user. */
  readonly current: Current;
  /** The users that the client holds, by key. */
  readonly store: query.Table<Key, User>;
  private readonly dispatcher: actions.Controller<Key, User, Action>;
  private readonly cfg: ClientConfig;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    const store = cache.createTable<Key, User>({
      name: "users",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    // Every write to a user reaches the client as actions.
    const dispatcher = new actions.Controller<Key, User, Action>({
      store,
      listed: (action) => actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      send: actions.sender(cfg.unary, "/user/dispatch", dispatchReqZ, dispatchResZ),
      reduce: reduceAll,
      createOf,
    });
    cache.listen(dispatcher.listener(ACTION_CHANNEL_NAME, scopedActionZ));
    const single = cache.queries<SingleParams, User, Key, User>({
      name: "user",
      table: store,
      // A user written after since keeps that write, since the fetch predates it.
      fetch: async (params) =>
        await store.track(async (since) => {
          const { records: users, seq } = await this.execRetrieve(params);
          checkSingle(params, users);
          store.ingest(users, { since, seq });
          return users.map((u) => u.key);
        }),
      compose: (records) => records[0],
      keyOf: (params) => params.key,
      single: true,
    });
    super(cache, {
      name: "user",
      table: store,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) => await this.execRetrieve(req),
        matches: (u, req) => matches(LINES, u, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
      single: { schema: singleParamsZ, space: single },
    });
    this.cfg = cfg;
    this.store = store;
    this.dispatcher = dispatcher;
    this.current = new Current({
      users: this,
      table: store,
      identity: cfg.identity,
      connection: cfg.connection,
    });
  }

  async create(user: New): Promise<User>;
  async create(users: New[]): Promise<User[]>;
  async create(users: New | New[]): Promise<User | User[]> {
    const isMany = Array.isArray(users);
    // Parsed once so a retried request keeps the keys it generated.
    const parsed = zod.parse(userZ.array(), array.toArray(users), { label: "user" });
    const res = await this.dispatcher.create(
      parsed.map(({ key }) => key),
      async (dispatchKey) =>
        await this.cfg.unary.send(
          "/user/create",
          { users: parsed, dispatchKey },
          createReqZ,
          createResZ,
        ),
    );
    this.store.set(res.users);
    return isMany ? res.users : util.requireFirst("user", res.users);
  }

  /**
   * Changes the username of the user's password. Sessions stay open. A client that
   * logged in with the password logs in again under the new username.
   * @throws {NotFoundError} if the user has no password.
   * @throws {AuthError} if another user holds the username.
   * @throws {AccessDeniedError} if the caller cannot retrieve or update the user.
   * @throws {ValidationError} if the username breaks the username rule of the Core.
   * @throws {Error} if the username is empty, has more than 64 characters, or holds a
   * space, a control character, or an invisible character.
   */
  async changeUsername(key: Key, username: string): Promise<void> {
    const { passwords } = this.cfg.auth;
    const [p] = await passwords.retrieve({ subjects: [resourceID(key)] });
    if (p == null) throw new NotFoundError(`User ${key} has no password`);
    await passwords.dispatch(p.key, password.setUsername({ username }));
  }

  async rename(key: Key, name: string): Promise<void> {
    await this.dispatch(key, set({ path: ["name"], value: name }));
  }

  /**
   * Gives the role to the users with the given keys in one transaction.
   * @throws {ValidationError} if a user is a root user or the role does not exist.
   * @throws {NotFoundError} if a user does not exist.
   * @throws {AccessDeniedError} if the caller cannot update the users, the role, or the
   * roles the users hold now.
   */
  async setRole(keys: Key | Key[], role: role.Key): Promise<void> {
    const keysArr = array.toArray(keys);
    const action = set({ path: ["role"], value: role });
    // A batch prefixes its errors with the request index, so one user skips it.
    const [first, ...rest] = keysArr;
    if (first != null && rest.length === 0) return await this.dispatch(first, action);
    await this.cfg.batch.send(
      keysArr.map((key) => ({
        endpoint: "/user/dispatch",
        payload: { key, actions: [action] },
        apply: () => query.partialUpdate(this.store, key, { role }),
      })),
    );
  }

  /**
   * Disables or enables the user. A disabled user cannot log in with any method, and
   * the Core ends their sessions and open streams. Their credentials stay, and work
   * again once the user is enabled.
   * @throws {ValidationError} if the user is a root user.
   * @throws {NotFoundError} if the user does not exist.
   * @throws {AccessDeniedError} if the caller cannot update the user, or cannot delete
   * the user when this ends a session.
   */
  async setDisabled(key: Key, disabled: boolean): Promise<void> {
    await this.dispatch(key, set({ path: ["disabled"], value: disabled }));
  }

  /**
   * Applies the actions to the cached user until the Core echoes them, and sends them
   * to the Core to apply in one transaction. Actions hold the snake_case form that the
   * Core stores. A refused send drops the actions from the cached user.
   * @throws {Error} if the cached user cannot hold an action, before any send.
   * @throws {ValidationError} if the user cannot hold an action.
   * @throws {NotFoundError} if the user does not exist.
   * @throws {AccessDeniedError} if the caller cannot update the user.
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
        await this.cfg.unary.send("/user/delete", { keys }, deleteReqZ, deleteResZ),
    });
  }

  private async execRetrieve(params: RetrieveParams): Promise<query.Answer<User>> {
    const res = await this.cfg.unary.send(
      "/user/retrieve",
      params,
      retrieveParamsZ,
      retrieveResponseZ,
    );
    return { records: res.users, seq: res.seq };
  }
}

export const resourceID = resource.createIDFactory<Key>("user");
export const TYPE_RESOURCE_ID = resourceID("");

const checkSingle = ({ key }: SingleParams, users: User[]): void => {
  if (users.length === 0) throw new NotFoundError(`No user with key ${key} found`);
  if (users.length > 1)
    throw new MultipleFoundError(`Multiple users found with key ${key}`);
};
