// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Connector, type Context, defaultConnector } from "@synnaxlabs/freighter";
import { id, url } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { auth } from "@/auth";
import {
  MissingCredentialsError,
  SessionEndedError,
  SessionRevokedError,
} from "@/index";
import {
  createEmptyRole,
  createTestAuthClient,
  createTestClient,
  createTestUser,
  TEST_CREDENTIALS,
  testClientParams,
} from "@/testutil";
import { Transport } from "@/transport";
import { user } from "@/user";

const DUMMY_CTX: Context = {
  target: "test",
  role: "client",
  protocol: "http",
  params: {},
};

const createTransport = (connector?: Connector) =>
  new Transport({
    url: new url.URL({
      host: testClientParams().host,
      port: Number(testClientParams().port),
    }),
    insecure: true,
    connector,
  });

// Node's fetch keeps no cookies, so this jar keeps them as a browser does.
const createCookieJar = () => {
  const cookies = new Map<string, string>();
  const connector: Connector = {
    fetch: async (target, init) => {
      const headers = { ...init.headers };
      if (cookies.size > 0)
        headers.Cookie = [...cookies].map(([k, v]) => `${k}=${v}`).join("; ");
      const res = await fetch(target, { ...init, headers });
      for (const header of res.headers.getSetCookie()) {
        const pair = mustAt(header.split(";"), 0);
        const eq = pair.indexOf("=");
        const name = pair.slice(0, eq);
        const value = pair.slice(eq + 1);
        if (value === "") cookies.delete(name);
        else cookies.set(name, value);
      }
      return res;
    },
    dial: defaultConnector().dial,
  };
  return { cookies, connector };
};

const makeClient = () => {
  const transport = createTransport();
  const client = new auth.Client(transport.unary, { credentials: TEST_CREDENTIALS });
  transport.use(client.middleware());
  return client;
};

const logIn = async (client: auth.Client) => {
  await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
};

describe("auth cookie sessions", () => {
  it("should end a cookie session once the browser drops its cookie", async () => {
    const owner = makeClient();
    await logIn(owner);
    let cookie: string | undefined =
      `synnax-session-${testClientParams().port}=${owner.token}`;
    const transport = createTransport();
    transport.use(async (ctx, next) => {
      if (cookie != null) ctx.params.Cookie = cookie;
      return await next(ctx);
    });
    const onFailure = vi.fn();
    const client = new auth.Client(transport.unary, { cookie: true }, { onFailure });
    transport.use(client.middleware());
    await client.sessions.retrieve();
    cookie = undefined;
    await expect(client.sessions.retrieve()).rejects.toThrow(SessionEndedError);
    expect(onFailure).toHaveBeenCalledOnce();
    expect(SessionEndedError.matches(mustAt(onFailure.mock.calls, 0)[0])).toBe(true);
    // the next request logs in again instead of going out with no session
    await expect(client.sessions.retrieve()).rejects.toThrow(MissingCredentialsError);
    expect(onFailure).toHaveBeenCalledTimes(2);
    await owner.logOut();
  });

  it("should report a revoked cookie session and keep it ended", async () => {
    const owner = makeClient();
    await logIn(owner);
    const { session, token } = owner;
    if (session == null) throw new Error("not logged in");
    const open = () => {
      const transport = createTransport();
      transport.use(async (ctx, next) => {
        ctx.params.Cookie = `synnax-session-${testClientParams().port}=${token}`;
        return await next(ctx);
      });
      const onFailure = vi.fn();
      const client = new auth.Client(transport.unary, { cookie: true }, { onFailure });
      transport.use(client.middleware());
      return { client, onFailure };
    };
    const live = open();
    await live.client.sessions.retrieve();
    await createTestClient().auth.sessions.delete(session.key);
    // the second client resumes the cookie after the revocation
    for (const { client, onFailure } of [live, open()]) {
      for (let i = 0; i < 2; i++)
        await expect(client.sessions.retrieve()).rejects.toThrow(SessionRevokedError);
      expect(onFailure).toHaveBeenCalledOnce();
    }
  });

  it("should log in again instead of ending a cookie session with credentials", async () => {
    const owner = makeClient();
    await logIn(owner);
    let cookie: string | undefined =
      `synnax-session-${testClientParams().port}=${owner.token}`;
    let logins = 0;
    const transport = createTransport();
    transport.use(async (ctx, next) => {
      if (ctx.target.endsWith("/auth/session/create")) logins++;
      if (cookie != null) ctx.params.Cookie = cookie;
      return await next(ctx);
    });
    const onFailure = vi.fn();
    const client = new auth.Client(
      transport.unary,
      { credentials: TEST_CREDENTIALS, cookie: true },
      { onFailure },
    );
    transport.use(client.middleware());
    await client.sessions.retrieve();
    expect(logins).toBe(1);
    cookie = undefined;
    // Node keeps no cookies, so each fresh session is lost the same way
    await expect(client.sessions.retrieve()).rejects.toThrow(MissingCredentialsError);
    expect(logins).toBeGreaterThan(1);
    expect(onFailure).toHaveBeenCalledOnce();
    expect(MissingCredentialsError.matches(mustAt(onFailure.mock.calls, 0)[0])).toBe(
      true,
    );
    await owner.logOut();
  });

  it("should end the session of a password change that answers late", async () => {
    const admin = createTestClient();
    const { key: role } = await createEmptyRole(admin);
    const createUser = async () =>
      await createTestUser(admin, {
        role,
        username: `cookie-password-${id.create()}`,
        password: "the-old-password",
      });
    const first = await createUser();
    const second = await createUser();
    const { cookies, connector } = createCookieJar();
    const transport = createTransport(connector);
    const client = new auth.Client(transport.unary, {
      credentials: { username: first.username, password: "the-old-password" },
      cookie: true,
    });
    transport.use(client.middleware());
    const responded = Promise.withResolvers<void>();
    const released = Promise.withResolvers<void>();
    transport.use(async (ctx, next) => {
      if (!ctx.target.endsWith("/auth/password/set")) return await next(ctx);
      try {
        return await next(ctx);
      } finally {
        responded.resolve();
        await released.promise;
      }
    });
    await client.sessions.retrieve();
    const before = [...cookies.values()];
    expect(before).toHaveLength(1);
    const change = client.passwords.set({
      password: "the-new-password",
      currentPassword: "the-old-password",
    });
    await responded.promise;
    // the late answer already replaced the cookie, as a browser would
    expect([...cookies.values()]).toHaveLength(1);
    expect([...cookies.values()]).not.toEqual(before);
    client.setCredentials({ username: second.username, password: "the-old-password" });
    released.resolve();
    await change;
    expect(cookies.size).toBe(0);
    const observer = createTestAuthClient({
      credentials: { username: first.username, password: "the-new-password" },
    });
    const sessions = await observer.sessions.retrieve();
    expect(sessions.map((s) => s.key)).toEqual([observer.session?.key]);
    await client.sessions.retrieve();
    expect(client.subject?.key).toEqual(user.resourceID(second.user.key).key);
    await client.logOut();
    await observer.logOut();
  });
});
