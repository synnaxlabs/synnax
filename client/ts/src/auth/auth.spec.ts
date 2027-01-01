// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Context, UnaryClient } from "@synnaxlabs/freighter";
import { errors, id, TimeSpan, url, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, test, vi } from "vitest";

import { auth } from "@/auth";
import {
  APIKeyUnavailableError,
  AuthError,
  BusyError,
  ExpiredTokenError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  NotFoundError,
  PasswordChangedError,
  SessionEndedError,
  SessionRevokedError,
  ValidationError,
} from "@/index";
import {
  createEmptyRole,
  createTestAuthClient,
  createTestClient,
  createTestUser,
  holdResponses,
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

const createTransport = (): Transport =>
  new Transport({
    url: new url.URL({
      host: testClientParams().host,
      port: Number(testClientParams().port),
    }),
    insecure: true,
  });

const createRetryClient = () => {
  const onFailure = vi.fn();
  const client = new auth.Client(
    createTransport().unary,
    { credentials: TEST_CREDENTIALS },
    { onFailure },
  );
  return { client, mw: client.middleware(), onFailure };
};

// Creates a client of the test user and the credentials of a second user, so a spec
// can race their logins. username() reads the user the client last saw.
const createLoginRace = async () => {
  const admin = createTestClient();
  const { key: role } = await createEmptyRole(admin);
  const user = await createTestUser(admin, { role });
  const second = { username: user.username, password: user.password };
  let name: string | undefined;
  const transport = createTransport();
  const client = new auth.Client(
    transport.unary,
    { credentials: TEST_CREDENTIALS },
    { onUser: (u) => (name = u?.name) },
  );
  transport.use(client.middleware());
  return { admin, second, client, username: () => name };
};

describe("auth", () => {
  test("valid credentials", async () => {
    const transport = createTransport();
    const client = new auth.Client(transport.unary, { credentials: TEST_CREDENTIALS });
    const mw = client.middleware();
    const res = await mw(DUMMY_CTX, async () => DUMMY_CTX);
    expect(res).toEqual(DUMMY_CTX);
  });

  test("invalid credentials", async () => {
    const transport = createTransport();
    const client = new auth.Client(transport.unary, {
      credentials: { username: TEST_CREDENTIALS.username, password: "wrong" },
    });
    const mw = client.middleware();
    await expect(mw(DUMMY_CTX, async () => DUMMY_CTX)).rejects.toThrow(
      InvalidCredentialsError,
    );
  });

  test("busy Core", async () => {
    const session = {
      key: uuid.create(),
      subject: { type: "user", key: uuid.create() },
      credential: uuid.create(),
      lastActive: 0,
    };
    const proofs: unknown[] = [];
    const unary: UnaryClient = {
      use: () => {},
      send: async (_, req, __, resSchema) => {
        proofs.push((req as { proof: unknown }).proof);
        if (proofs.length === 1) throw new BusyError("too many password checks");
        return resSchema.parse({ token: "sys_token", session });
      },
    };
    const onFailure = vi.fn();
    const client = new auth.Client(
      unary,
      { credentials: TEST_CREDENTIALS },
      { onFailure },
    );
    const mw = client.middleware();
    await expect(mw(DUMMY_CTX, async () => DUMMY_CTX)).rejects.toThrow(BusyError);
    expect(onFailure).not.toHaveBeenCalled();
    expect(await mw(DUMMY_CTX, async () => DUMMY_CTX)).toEqual(DUMMY_CTX);
    expect(proofs).toEqual([
      { method: "password", ...TEST_CREDENTIALS },
      { method: "password", ...TEST_CREDENTIALS },
    ]);
  });

  describe("token retry", () => {
    const ERROR_TYPES = [InvalidTokenError, ExpiredTokenError];
    ERROR_TYPES.forEach((ErrorType) => {
      it(`should re-authenticate and retry the request for ${ErrorType.name}`, async () => {
        const { client, mw, onFailure } = createRetryClient();
        let isFirst = true;
        let tkOne: string | undefined;
        let tkTwo: string | undefined;
        const res = await mw(DUMMY_CTX, async () => {
          if (isFirst) {
            isFirst = false;
            tkOne = client.token;
            throw new ErrorType();
          }
          tkTwo = client.token;
          return DUMMY_CTX;
        });
        expect(res).toEqual(DUMMY_CTX);
        expect(tkOne).toBeDefined();
        expect(tkTwo).toBeDefined();
        expect(onFailure).not.toHaveBeenCalled();
      });
    });

    it("should fail and report the failure after MAX_RETRIES", async () => {
      const { mw, onFailure } = createRetryClient();
      await expect(
        mw(DUMMY_CTX, async () => {
          throw new InvalidTokenError();
        }),
      ).rejects.toThrow(InvalidTokenError);
      expect(onFailure).toHaveBeenCalledOnce();
      expect(InvalidTokenError.matches(onFailure.mock.calls[0][0])).toBe(true);
    });

    it("should not report a rejected session that new credentials replaced", async () => {
      const { client, mw, onFailure } = createRetryClient();
      await expect(
        mw(DUMMY_CTX, async () => {
          client.setCredentials(TEST_CREDENTIALS);
          throw new InvalidTokenError();
        }),
      ).rejects.toThrow(InvalidTokenError);
      expect(onFailure).not.toHaveBeenCalled();
    });
  });

  describe("revocation", () => {
    const REVOKED = [SessionRevokedError, PasswordChangedError];
    it.each(REVOKED)("should decode %o", (ErrorType) => {
      const decoded = errors.decode({ type: ErrorType.TYPE, data: "refused" });
      expect(ErrorType.matches(decoded)).toBe(true);
      expect(InvalidTokenError.matches(decoded)).toBe(true);
    });

    // One client of a new user, and an administrator that can end its sessions.
    const openRevocable = async (authority: "password" | "key") => {
      const admin = createTestClient();
      const { key: role } = await createEmptyRole(admin);
      const { username, password, user: u } = await createTestUser(admin, { role });
      const id = user.resourceID(u.key);
      const credentials = { username, password };
      const transport = createTransport();
      const onFailure = vi.fn();
      const client = new auth.Client(
        transport.unary,
        authority === "password"
          ? { credentials }
          : {
              apiKey: (await admin.auth.apiKeys.create({ subject: id, name: "k" }))
                .token,
            },
        { onFailure },
      );
      transport.use(client.middleware());
      const [session] = await client.sessions.retrieve();
      const open = async () => await admin.auth.sessions.retrieve([id]);
      return { admin, id, client, credentials, session, onFailure, open };
    };

    it("should not log in again with a password after a revocation", async () => {
      const { admin, client, credentials, session, onFailure, open } =
        await openRevocable("password");
      await admin.auth.sessions.delete(session.key);
      for (let i = 0; i < 2; i++)
        await expect(client.sessions.retrieve()).rejects.toThrow(SessionRevokedError);
      expect(await open()).toEqual([]);
      expect(onFailure).toHaveBeenCalledOnce();
      client.setCredentials(credentials);
      expect(await client.sessions.retrieve()).toHaveLength(1);
    });

    it("should say that the password changed after a reset", async () => {
      const { admin, id, client, onFailure } = await openRevocable("password");
      await admin.auth.passwords.set({ subject: id, password: "a-new-long-password" });
      await expect(client.sessions.retrieve()).rejects.toThrow(PasswordChangedError);
      expect(PasswordChangedError.matches(onFailure.mock.calls[0][0])).toBe(true);
    });

    it("should log in again with an API key after a revocation", async () => {
      const { admin, client, session, onFailure } = await openRevocable("key");
      await admin.auth.sessions.delete(session.key);
      const [next] = await client.sessions.retrieve();
      expect(next.key).not.toEqual(session.key);
      expect(onFailure).not.toHaveBeenCalled();
    });

    it("should report a resumed session as revoked on each request", async () => {
      const { admin, client: opener, session } = await openRevocable("password");
      const token = opener.token;
      await admin.auth.sessions.delete(session.key);
      const transport = createTransport();
      const client = new auth.Client(transport.unary, { token });
      transport.use(client.middleware());
      for (let i = 0; i < 2; i++)
        await expect(client.sessions.retrieve()).rejects.toThrow(SessionRevokedError);
    });

    it.each([InvalidTokenError, ExpiredTokenError])(
      "should log in again when a session ended with %o",
      async (ErrorType) => {
        const { client, mw, onFailure } = createRetryClient();
        const tokens: (string | undefined)[] = [];
        await mw(DUMMY_CTX, async () => {
          tokens.push(client.token);
          if (tokens.length === 1) throw new SessionEndedError();
          if (tokens.length === 2) throw new ErrorType();
          return DUMMY_CTX;
        });
        expect(tokens).toHaveLength(3);
        expect(tokens[1]).toEqual(tokens[0]);
        expect(tokens[2]).not.toEqual(tokens[0]);
        expect(onFailure).not.toHaveBeenCalled();
      },
    );

    it("should log in at once with an API key when a stream ended", async () => {
      const { client, onFailure } = await openRevocable("key");
      const tokens: (string | undefined)[] = [];
      await client.middleware()(DUMMY_CTX, async () => {
        tokens.push(client.token);
        if (tokens.length === 1) throw new SessionEndedError();
        return DUMMY_CTX;
      });
      expect(tokens).toHaveLength(2);
      expect(tokens[1]).not.toEqual(tokens[0]);
      expect(onFailure).not.toHaveBeenCalled();
    });

    it("should ask why a stream ended before it logs in again", async () => {
      const { client, mw, onFailure } = createRetryClient();
      const tokens: (string | undefined)[] = [];
      await expect(
        mw(DUMMY_CTX, async () => {
          tokens.push(client.token);
          throw tokens.length === 1
            ? new SessionEndedError()
            : new SessionRevokedError();
        }),
      ).rejects.toThrow(SessionRevokedError);
      expect(tokens[0]).toBeDefined();
      expect(tokens).toEqual([tokens[0], tokens[0]]);
      expect(onFailure).toHaveBeenCalledOnce();
    });
  });

  describe("retrieveMethods", () => {
    const client = auth.createTokenlessClient({
      host: testClientParams().host,
      port: Number(testClientParams().port),
      insecure: true,
    });
    it("should list the methods the Core accepts without logging in", async () => {
      const methods = await auth.retrieveMethods(client);
      expect(methods.toSorted()).toEqual(["api_key", "password"]);
    });
    it("should serve repeated requests through one client", async () => {
      const [first, second] = await Promise.all([
        auth.retrieveMethods(client),
        auth.retrieveMethods(client),
      ]);
      expect(second).toEqual(first);
      expect(await auth.retrieveMethods(client)).toEqual(first);
    });
    it("should use TLS when insecure is left out", async () => {
      const { host, port } = testClientParams();
      const tls = auth.createTokenlessClient({ host, port });
      await expect(auth.retrieveMethods(tls)).rejects.toThrow("does not use TLS");
    });

    it.each([
      ["alone", { secure: false }, 1],
      ["next to an agreeing insecure", { insecure: true, secure: false }, 0],
    ])(
      "should read the deprecated secure %s as its inverse",
      async (_, tls, warnings) => {
        const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
        const { host, port } = testClientParams();
        const cleartext = auth.createTokenlessClient({ host, port, ...tls });
        expect((await auth.retrieveMethods(cleartext)).toSorted()).toEqual([
          "api_key",
          "password",
        ]);
        expect(warn).toHaveBeenCalledTimes(warnings);
        warn.mockRestore();
      },
    );

    it("should reject insecure and the deprecated secure that disagree", () => {
      const { host, port } = testClientParams();
      const tls = { insecure: true, secure: true };
      expect(() => auth.createTokenlessClient({ host, port, ...tls })).toThrow(
        "insecure and secure disagree",
      );
    });
  });

  describe("createSession", () => {
    const tokenless = auth.createTokenlessClient({
      host: testClientParams().host,
      port: Number(testClientParams().port),
      insecure: true,
    });
    it("should open a session without a logged-in client", async () => {
      const { token, session } = await auth.createSession(tokenless, {
        method: "password",
        ...TEST_CREDENTIALS,
      });
      expect(token.startsWith("sys_")).toBe(true);
      expect(session.subject.type).toBe("user");
    });

    it("should name the client of the session", async () => {
      const { session } = await auth.createSession(
        tokenless,
        { method: "password", ...TEST_CREDENTIALS },
        "Test bench",
      );
      expect(session.origin?.client).toEqual("Test bench");
    });

    it("should reject a wrong password", async () => {
      await expect(
        auth.createSession(tokenless, {
          method: "password",
          username: TEST_CREDENTIALS.username,
          password: "x",
        }),
      ).rejects.toThrow(InvalidCredentialsError);
    });
  });

  describe("resetCredentials", () => {
    it("should replace every credential of another user", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const { user: u, username, password } = await createTestUser(client, { role });
      const subject = user.resourceID(u.key);
      const { token } = await client.auth.apiKeys.create({ subject, name: "script" });
      await createTestAuthClient({ apiKey: token }).sessions.retrieve();
      await client.auth.resetCredentials({ user: u.key, password: "the-new-password" });
      expect(await client.auth.apiKeys.retrieve([subject])).toEqual([]);
      expect(await client.auth.sessions.retrieve([subject])).toEqual([]);
      for (const old of [{ apiKey: token }, { credentials: { username, password } }])
        await expect(createTestAuthClient(old).sessions.retrieve()).rejects.toThrow(
          InvalidCredentialsError,
        );
      await createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      }).sessions.retrieve();
    });

    it("should throw for a user that does not exist", async () => {
      await expect(
        createTestClient().auth.resetCredentials({ user: uuid.create() }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should refuse a short password before it sends the request", async () => {
      await expect(
        createTestClient().auth.resetCredentials({
          user: uuid.create(),
          password: "short",
        }),
      ).rejects.toThrow("Password must be at least 15 characters long");
    });
  });

  describe("redeemInvite", () => {
    it("should send the name of the client", async () => {
      // The test Core accepts no provider, so the spec stops at the request.
      const send = vi.fn().mockRejectedValue(new Error("stop"));
      await expect(
        auth.redeemInvite(
          { send, use: vi.fn() },
          {
            token: "syi_token",
            credentials: {
              provider: "idp",
              code: "code",
              verifier: "verifier",
              redirectUri: "http://127.0.0.1:4242/callback",
            },
            name: "Test bench",
          },
        ),
      ).rejects.toThrow("stop");
      expect(send.mock.calls[0][1]).toMatchObject({ client: "Test bench" });
    });

    it("should refuse an invite while the Core accepts no provider", async () => {
      await expect(
        auth.redeemInvite(
          auth.createTokenlessClient({
            host: testClientParams().host,
            port: Number(testClientParams().port),
            insecure: true,
          }),
          {
            token: "syi_token",
            credentials: {
              provider: "idp",
              code: "code",
              verifier: "verifier",
              redirectUri: "http://127.0.0.1:4242/callback",
            },
          },
        ),
      ).rejects.toThrow(ValidationError);
    });
  });

  describe("redeemInviteWithPassword", () => {
    it("should log the invited user in, and work one time", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const invited = await client.users.create({ name: id.create(), role });
      const { token } = await client.auth.oidc.invites.create(invited.key);
      const tokenless = auth.createTokenlessClient({
        host: testClientParams().host,
        port: Number(testClientParams().port),
        insecure: true,
      });
      const credentials = { username: id.create(), password: "invited-password" };
      const res = await auth.redeemInviteWithPassword(tokenless, {
        token,
        credentials,
      });
      expect(res.token).toMatch(/^sys_/);
      expect(res.session.subject).toEqual(user.resourceID(invited.key));
      const { session } = await auth.createSession(tokenless, {
        method: "password",
        ...credentials,
      });
      expect(session.subject).toEqual(user.resourceID(invited.key));
      await expect(
        auth.redeemInviteWithPassword(tokenless, { token, credentials }),
      ).rejects.toThrow(InvalidCredentialsError);
    });

    it("should name the client of the session it opens", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const invited = await client.users.create({ name: id.create(), role });
      const { token } = await client.auth.oidc.invites.create(invited.key);
      const { session } = await auth.redeemInviteWithPassword(
        auth.createTokenlessClient({
          host: testClientParams().host,
          port: Number(testClientParams().port),
          insecure: true,
        }),
        {
          token,
          credentials: { username: id.create(), password: "invited-password" },
          name: "Test bench",
        },
      );
      expect(session.origin?.client).toEqual("Test bench");
    });

    it("should refuse a short password before it sends the invite", async () => {
      await expect(
        auth.redeemInviteWithPassword(
          auth.createTokenlessClient({
            host: testClientParams().host,
            port: Number(testClientParams().port),
            insecure: true,
          }),
          {
            token: "syi_token",
            credentials: { username: id.create(), password: "short" },
          },
        ),
      ).rejects.toThrow("Password must be at least 15 characters long");
    });

    it("should give one error for a token that redeems nothing", async () => {
      await expect(
        auth.redeemInviteWithPassword(
          auth.createTokenlessClient({
            host: testClientParams().host,
            port: Number(testClientParams().port),
            insecure: true,
          }),
          {
            token: "syi_token",
            credentials: { username: id.create(), password: "invited-password" },
          },
        ),
      ).rejects.toThrow(InvalidCredentialsError);
    });
  });

  describe("retrieveProviders", () => {
    it("should list no providers when the Core sets none", async () => {
      const providers = await auth.retrieveProviders(
        auth.createTokenlessClient({
          host: testClientParams().host,
          port: Number(testClientParams().port),
          insecure: true,
        }),
      );
      expect(providers).toEqual([]);
    });
  });

  describe("sessions", () => {
    const makeClient = (
      credentials: auth.Credentials = TEST_CREDENTIALS,
      observer: auth.Observer = {},
    ) => {
      const transport = createTransport();
      const client = new auth.Client(transport.unary, { credentials }, observer);
      transport.use(client.middleware());
      return client;
    };
    const makeResumed = (token: string, observer: auth.Observer = {}) => {
      const transport = createTransport();
      const client = new auth.Client(transport.unary, { token }, observer);
      transport.use(client.middleware());
      return client;
    };
    const logIn = async (client: auth.Client) => {
      await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
    };

    it("should hold the session and subject after login", async () => {
      const client = makeClient();
      await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      expect(client.session).toBeDefined();
      expect(client.subject?.type).toEqual("user");
    });

    it("should renew, list, and end its session", async () => {
      const client = makeClient();
      await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      const key = client.session?.key;
      expect(key).toBeDefined();
      await client.renew();
      const before = await client.sessions.retrieve();
      expect(before.map((s) => s.key)).toContain(key);
      await client.logOut();
      expect(client.authenticated).toBe(false);
      const observer = makeClient();
      const after = await observer.sessions.retrieve();
      expect(after.map((s) => s.key)).not.toContain(key);
    });

    it("should end its session through the deprecated logout alias", async () => {
      const client = makeClient();
      await logIn(client);
      const legacy: { logout: () => Promise<void> } = client;
      await legacy.logout();
      expect(client.authenticated).toBe(false);
    });

    it("should stay logged out until new credentials are set", async () => {
      const client = makeClient();
      await logIn(client);
      await client.logOut();
      await expect(client.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      expect(client.authenticated).toBe(false);
      client.setCredentials(TEST_CREDENTIALS);
      await logIn(client);
      expect(client.authenticated).toBe(true);
      await client.logOut();
    });

    it("should forget the credentials when logging out before a login", async () => {
      const client = makeClient();
      await client.logOut();
      await expect(client.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
    });

    it("should forget a saved token when logging out before a resume", async () => {
      const owner = makeClient();
      await logIn(owner);
      const token = owner.token;
      if (token == null) throw new Error("expected a token");
      const resumed = makeResumed(token);
      await resumed.logOut();
      await expect(resumed.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      await owner.logOut();
    });

    it("should not open a new session when logging out of an ended session", async () => {
      const admin = createTestClient();
      const { key: role } = await createEmptyRole(admin);
      const { username, password } = await createTestUser(admin, {
        role,
        password: "synnax-password",
      });
      const credentials = { username, password };
      const ending = makeClient(credentials);
      const other = makeClient(credentials);
      await logIn(ending);
      await logIn(other);
      const key = ending.session?.key;
      if (key == null) throw new Error("expected a session");
      await other.sessions.delete(key);
      await ending.logOut();
      expect(ending.authenticated).toBe(false);
      const sessions = await other.sessions.retrieve();
      expect(sessions.map((s) => s.key)).toEqual([other.session?.key]);
      await admin.close();
    });

    it("should end a session whose resume is still in flight", async () => {
      const owner = makeClient();
      await logIn(owner);
      const token = owner.token;
      if (token == null) throw new Error("expected a token");
      const resumed = makeResumed(token);
      const resuming = logIn(resumed);
      await resumed.logOut();
      await resuming;
      expect(resumed.authenticated).toBe(false);
      const observer = makeClient();
      const keys = (await observer.sessions.retrieve()).map((s) => s.key);
      expect(keys).not.toContain(owner.session?.key);
      await observer.logOut();
    });

    it("should end each session when two logouts overlap", async () => {
      const client = makeClient();
      await logIn(client);
      const first = client.session?.key;
      const firstLogout = client.logOut();
      client.setCredentials(TEST_CREDENTIALS);
      await logIn(client);
      const second = client.session?.key;
      await Promise.all([firstLogout, client.logOut()]);
      expect(second).not.toEqual(first);
      const observer = makeClient();
      const keys = (await observer.sessions.retrieve()).map((s) => s.key);
      expect(keys).not.toContain(first);
      expect(keys).not.toContain(second);
      await observer.logOut();
    });

    it("should not log in again for a request that fails during the logout", async () => {
      const client = createTestClient();
      // registered before the hold, so it runs after the hold releases
      onTestFinished(async () => await client.close());
      await client.connect();
      const deleting = holdResponses(
        client,
        "/auth/session/delete",
        "transport",
        "unaryNoRetry",
      );
      const logout = client.auth.logOut();
      // The Core ended the session, so this request fails on its token and retries.
      await deleting.responded;
      await expect(client.channels.retrieve(["no-such-channel"])).rejects.toThrow(
        MissingCredentialsError,
      );
      deleting.release();
      await logout;
      expect(client.auth.authenticated).toBe(false);
    });

    it("should resume a session from its token", async () => {
      const first = makeClient();
      await first.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      const token = first.token;
      expect(token).toBeDefined();
      const transport = createTransport();
      let succeeded = false;
      let username: string | undefined;
      const resumed = new auth.Client(
        transport.unary,
        { token },
        {
          onUser: (u) => (username = u?.name),
          onSuccess: () => (succeeded = true),
        },
      );
      transport.use(resumed.middleware());
      await resumed.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      expect(succeeded).toBe(true);
      expect(resumed.session?.key).toEqual(first.session?.key);
      expect(username).toEqual(TEST_CREDENTIALS.username);
      await expect(resumed.renew().then((s) => s.key)).resolves.toEqual(
        first.session?.key,
      );
    });

    it("should report a dead token as a credential failure", async () => {
      const transport = createTransport();
      let failure: Error | undefined;
      const client = new auth.Client(
        transport.unary,
        { token: "sys_dead" },
        { onFailure: (e) => (failure = e) },
      );
      transport.use(client.middleware());
      await expect(
        client.middleware()(DUMMY_CTX, async () => DUMMY_CTX),
      ).rejects.toSatisfy((e) => AuthError.matches(e));
      expect(failure).toBeDefined();
      expect(client.authenticated).toBe(false);
    });

    it("should keep a saved token when the Core cannot be reached", async () => {
      // A browser reports the blocked port as an unreachable Core, which retries.
      const transport = new Transport({
        url: new url.URL({ host: "localhost", port: 1 }),
        retry: { maxRetries: 0 },
        insecure: true,
      });
      let failure: Error | undefined;
      const client = new auth.Client(
        transport.unary,
        { token: "sys_saved" },
        { onFailure: (e) => (failure = e) },
      );
      transport.use(client.middleware());
      const attempt = async () =>
        await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      await expect(attempt()).rejects.toSatisfy((e) => !AuthError.matches(e));
      // The token is still there to try: a second attempt reaches for the Core again
      // instead of failing for want of credentials.
      await expect(attempt()).rejects.toSatisfy((e) => !AuthError.matches(e));
      expect(failure).toBeUndefined();
    });

    it("should need credentials once the Core has rejected the token", async () => {
      const client = makeResumed("sys_dead");
      const attempt = async () =>
        await client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      await expect(attempt()).rejects.toSatisfy((e) => AuthError.matches(e));
      await expect(attempt()).rejects.toThrow(MissingCredentialsError);
    });

    it("should report a cookie resume with no cookie as missing credentials", async () => {
      const transport = createTransport();
      const client = new auth.Client(transport.unary, { cookie: true });
      await expect(
        client.middleware()(DUMMY_CTX, async () => DUMMY_CTX),
      ).rejects.toThrow(MissingCredentialsError);
    });

    it("should let the newest login win when two interleave", async () => {
      const { admin, second, client, username } = await createLoginRace();
      const first = client.middleware()(DUMMY_CTX, async () => DUMMY_CTX);
      client.setCredentials(second);
      await logIn(client);
      await first;
      expect(username()).toEqual(second.username);
      await admin.close();
    });

    it("should keep a newer login when an older renew answers late", async () => {
      const { admin, second, client, username } = await createLoginRace();
      await logIn(client);
      const first = client.session?.key;
      const renewing = client.renew();
      client.setCredentials(second);
      await logIn(client);
      const newer = client.session?.key;
      await renewing;
      expect(newer).not.toEqual(first);
      expect(client.session?.key).toEqual(newer);
      expect(username()).toEqual(second.username);
      await admin.close();
    });

    it("should keep a newer login when an older request is rejected late", async () => {
      const { admin, second, client, username } = await createLoginRace();
      await logIn(client);
      let reject: (() => void) | undefined;
      let calls = 0;
      const late = client.middleware()(DUMMY_CTX, async (ctx) => {
        calls += 1;
        if (calls > 1) return ctx;
        await new Promise<void>((resolve) => (reject = resolve));
        throw new InvalidTokenError();
      });
      await expect.poll(() => reject).toBeDefined();
      client.setCredentials(second);
      await logIn(client);
      const newer = client.session?.key;
      reject?.();
      await late;
      expect(client.session?.key).toEqual(newer);
      expect(username()).toEqual(second.username);
      await admin.close();
    });

    it("should end its own session when released", async () => {
      const client = makeClient();
      await logIn(client);
      const key = client.session?.key;
      await client.release();
      expect(client.authenticated).toBe(false);
      const observer = makeClient();
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).not.toContain(key);
    });

    it("should end a session whose login is still in flight when released", async () => {
      const transport = createTransport();
      let key: string | undefined;
      const client = new auth.Client(
        transport.unary,
        { credentials: TEST_CREDENTIALS },
        { onSuccess: () => (key = client.session?.key) },
      );
      transport.use(client.middleware());
      const logging = logIn(client);
      await client.release();
      await logging;
      expect(client.authenticated).toBe(false);
      expect(key).toBeDefined();
      const observer = makeClient();
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).not.toContain(key);
    });

    it("should leave a persistent session open when released", async () => {
      const transport = createTransport();
      const client = new auth.Client(transport.unary, {
        credentials: TEST_CREDENTIALS,
        persistent: true,
      });
      transport.use(client.middleware());
      await logIn(client);
      const token = client.token;
      if (token == null) throw new Error("expected a token");
      await client.release();
      const resumed = makeResumed(token);
      await logIn(resumed);
      expect(resumed.authenticated).toBe(true);
      await resumed.logOut();
    });

    it("should leave a resumed session open when released", async () => {
      const owner = makeClient();
      await logIn(owner);
      const token = owner.token;
      if (token == null) throw new Error("expected a token");
      const resumed = makeResumed(token);
      await logIn(resumed);
      await resumed.release();
      expect(resumed.authenticated).toBe(false);
      await expect(owner.renew().then((s) => s.key)).resolves.toEqual(
        owner.session?.key,
      );
    });

    it("should keep a newer session when a request on an older one fails", async () => {
      const client = makeClient();
      await logIn(client);
      let newer: string | undefined;
      let failed = false;
      await client.middleware()(DUMMY_CTX, async (ctx) => {
        if (failed) return ctx;
        failed = true;
        let rejected = false;
        await client.middleware()(DUMMY_CTX, async (inner) => {
          if (rejected) return inner;
          rejected = true;
          throw new InvalidTokenError();
        });
        newer = client.token;
        throw new SessionEndedError();
      });
      expect(newer).toBeDefined();
      expect(client.token).toEqual(newer);
      await client.logOut();
    });

    it("should decode a session ended error", () => {
      // A transport registers the decoders of every error the Core sends.
      new Transport({
        url: new url.URL({ host: "localhost", port: 1 }),
        insecure: true,
      });
      expect(
        SessionEndedError.matches(
          errors.decode({ type: "sy.auth.session_ended", data: "ended" }),
        ),
      ).toBe(true);
    });
  });

  describe("OpenID Connect login", () => {
    const CODE: auth.OIDCCredentials = {
      provider: "idp",
      code: "code",
      verifier: "verifier",
      redirectUri: "http://127.0.0.1:4242/callback",
    };
    const SESSION = {
      key: uuid.create(),
      subject: { type: "user", key: uuid.create() },
      credential: uuid.create(),
      lastActive: 0,
    };

    // records each request and answers a login or a renewal like a Core would, after
    // failing the first `unreachable` requests as a refused connection does
    const createRecordingUnary = (unreachable = 0) => {
      const sent: { target: string; req: unknown; params?: Record<string, string> }[] =
        [];
      let failures = unreachable;
      const unary: UnaryClient = {
        use: () => {},
        send: async (target, req, _, resSchema, params) => {
          sent.push({ target, req, params });
          if (failures > 0) {
            failures -= 1;
            throw new Error("connection refused");
          }
          return resSchema.parse(
            target.endsWith("/auth/session/create")
              ? { token: "sys_token", session: SESSION }
              : { session: SESSION },
          );
        },
      };
      return { unary, sent };
    };

    it("should end the session that replaces its own when released", async () => {
      const replacement = { ...SESSION, key: uuid.create() };
      const sent: { target: string; req: unknown }[] = [];
      const unary: UnaryClient = {
        use: () => {},
        send: async (target, req, _, resSchema) => {
          sent.push({ target, req });
          if (target.endsWith("/auth/session/create"))
            return resSchema.parse({ token: "sys_token", session: SESSION });
          if (target.endsWith("/auth/password/set"))
            return resSchema.parse({ token: "sys_new", session: replacement });
          return resSchema.parse({});
        },
      };
      const client = new auth.Client(unary, { oidc: CODE });
      await client.middleware()(DUMMY_CTX, async (ctx) => ctx);
      await client.passwords.set({ password: "the-new-password" });
      await client.release();
      expect(sent.at(-1)).toEqual({
        target: "/auth/session/delete",
        req: { keys: [replacement.key] },
      });
    });

    it("should log in once with the code, then resume its session", async () => {
      const { unary, sent } = createRecordingUnary();
      const client = new auth.Client(unary, { oidc: CODE });
      const mw = client.middleware();
      let failed = false;
      await mw(DUMMY_CTX, async (ctx) => {
        if (failed) return ctx;
        failed = true;
        throw new InvalidTokenError("expired");
      });
      expect(sent.map((r) => r.target)).toEqual([
        "/auth/session/create",
        "/auth/session/renew",
      ]);
      expect(sent[0].req).toEqual({ proof: { method: "oidc", ...CODE } });
      expect(sent[1].params).toEqual({ "synnax-own-token": "sys_token" });
    });

    it("should keep the code through a login that never reached the Core", async () => {
      const { unary, sent } = createRecordingUnary(1);
      const client = new auth.Client(unary, { oidc: CODE });
      const mw = client.middleware();
      await expect(mw(DUMMY_CTX, async (ctx) => ctx)).rejects.toThrow(
        "connection refused",
      );
      await mw(DUMMY_CTX, async (ctx) => ctx);
      expect(sent.map((r) => r.req)).toEqual([
        { proof: { method: "oidc", ...CODE } },
        { proof: { method: "oidc", ...CODE } },
      ]);
    });

    it("should not resume a code login that a newer login replaced", async () => {
      const sent: { target: string; req: unknown; params?: Record<string, string> }[] =
        [];
      let answerCode: (() => void) | undefined;
      const unary: UnaryClient = {
        use: () => {},
        send: async (target, req, _, resSchema, params) => {
          sent.push({ target, req, params });
          if (!target.endsWith("/auth/session/create"))
            return resSchema.parse(
              target.endsWith("/auth/session/renew") ? { session: SESSION } : {},
            );
          const { proof } = req as { proof: { method: string } };
          if (proof.method === "oidc")
            await new Promise<void>((resolve) => (answerCode = resolve));
          return resSchema.parse({ token: `sys_${proof.method}`, session: SESSION });
        },
      };
      const client = new auth.Client(unary, { oidc: CODE });
      const stale = client.middleware()(DUMMY_CTX, async (ctx) => ctx);
      await expect.poll(() => answerCode).toBeDefined();
      client.setCredentials(TEST_CREDENTIALS);
      await client.middleware()(DUMMY_CTX, async (ctx) => ctx);
      await client.logOut();
      answerCode?.();
      await expect(stale).rejects.toThrow("no credentials, API key, token, or cookie");
      await expect(client.middleware()(DUMMY_CTX, async (ctx) => ctx)).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      expect(sent.filter((r) => r.target.endsWith("/auth/session/renew"))).toEqual([]);
    });

    it("should forget the code when logging out before a login", async () => {
      const { unary, sent } = createRecordingUnary();
      const client = new auth.Client(unary, { oidc: CODE });
      await client.logOut();
      await expect(client.middleware()(DUMMY_CTX, async (ctx) => ctx)).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      expect(sent).toEqual([]);
    });

    it("should end the session it opened after resuming it", async () => {
      const { unary, sent } = createRecordingUnary();
      const client = new auth.Client(unary, { oidc: CODE });
      const mw = client.middleware();
      let failed = false;
      await mw(DUMMY_CTX, async (ctx) => {
        if (failed) return ctx;
        failed = true;
        throw new InvalidTokenError("expired");
      });
      await client.release();
      expect(sent.map((r) => r.target)).toEqual([
        "/auth/session/create",
        "/auth/session/renew",
        "/auth/session/delete",
      ]);
    });

    it("should reject an OpenID Connect code given with an API key", () => {
      expect(
        () =>
          new auth.Client(createRecordingUnary().unary, {
            oidc: CODE,
            apiKey: "syk_key",
          }),
      ).toThrow(/one of a username and password, an API key, or an OpenID Connect/);
    });
  });

  describe("API key login", () => {
    const makeClient = (authority: auth.Authority) => {
      const transport = createTransport();
      const client = new auth.Client(transport.unary, authority);
      transport.use(client.middleware());
      return client;
    };

    it("should forget an API key when logging out before a login", async () => {
      const keyed = makeClient({ apiKey: `syk_${id.create()}secret` });
      await keyed.logOut();
      await expect(keyed.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
    });

    it("should forget its key on logout", async () => {
      const owner = makeClient({ credentials: TEST_CREDENTIALS });
      const { token, key } = await owner.apiKeys.create({ name: "logout" });
      const keyed = makeClient({ apiKey: token });
      await keyed.sessions.retrieve();
      await keyed.logOut();
      await expect(keyed.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      await owner.apiKeys.delete(key.key);
    });

    it("should log in with a key it loads", async () => {
      const owner = makeClient({ credentials: TEST_CREDENTIALS });
      const { token, key } = await owner.apiKeys.create({ name: "loaded" });
      const keyed = makeClient({ loadAPIKey: async () => token });
      await keyed.sessions.retrieve();
      expect(keyed.session?.credential).toEqual(key.key);
      await owner.apiKeys.delete(key.key);
    });

    it("should load the key again after a load fails", async () => {
      const loadAPIKey = vi
        .fn<() => Promise<string>>()
        .mockRejectedValueOnce(new Error("helper failed"))
        .mockResolvedValue(`syk_${id.create()}secret`);
      const keyed = makeClient({ loadAPIKey });
      await expect(keyed.sessions.retrieve()).rejects.toThrow("helper failed");
      await expect(keyed.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
      expect(loadAPIKey).toHaveBeenCalledTimes(2);
    });

    it("should load the key again after the Core rejects it", async () => {
      const unary: UnaryClient = {
        use: () => {},
        send: async () => {
          throw new InvalidCredentialsError("invalid API key");
        },
      };
      const loadAPIKey = vi
        .fn<() => Promise<string>>()
        .mockResolvedValueOnce("syk_old")
        .mockResolvedValue("syk_new");
      const mw = new auth.Client(unary, { loadAPIKey }).middleware();
      await expect(mw(DUMMY_CTX, async () => DUMMY_CTX)).rejects.toThrow(
        InvalidCredentialsError,
      );
      await expect(mw(DUMMY_CTX, async () => DUMMY_CTX)).rejects.toThrow(
        InvalidCredentialsError,
      );
      expect(loadAPIKey).toHaveBeenCalledTimes(2);
    });

    it("should fail the login with the error of a load", async () => {
      const keyed = makeClient({
        loadAPIKey: async () => {
          throw new Error("no keychain");
        },
      });
      await expect(keyed.sessions.retrieve()).rejects.toThrow(
        new APIKeyUnavailableError("no keychain"),
      );
    });

    it("should reject a key the Core never issued", async () => {
      const keyed = makeClient({ apiKey: `syk_${id.create()}secret` });
      await expect(keyed.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
    });

    it("should connect a Synnax client with a key", async () => {
      const owner = createTestClient();
      const { token, key } = await owner.auth.apiKeys.create({ name: "client" });
      const keyed = createTestClient({
        username: undefined,
        password: undefined,
        apiKey: token,
      });
      await keyed.auth.sessions.retrieve();
      expect(keyed.auth.subject).toEqual(key.subject);
      // An open client keeps asking the Core, and the delete ends its session.
      await keyed.close();
      await owner.auth.apiKeys.delete(key.key);
    });

    it("should reject an API key given with a username and password", () => {
      expect(() => createTestClient({ apiKey: "syk_key" })).toThrow(
        /one of a username and password, an API key, or an OpenID Connect code/,
      );
    });

    it("should reject an auth client given both credentials and an API key", () => {
      expect(() =>
        makeClient({ credentials: TEST_CREDENTIALS, apiKey: "syk_key" }),
      ).toThrow(
        /one of a username and password, an API key, or an OpenID Connect code/,
      );
    });
  });

  describe("setCredentials", () => {
    it("should log in again for a request waiting on a login it made stale", async () => {
      const { admin, second, client, username } = await createLoginRace();
      const next = vi.fn(async (ctx: Context) => ctx);
      const sent = client.middleware()({ ...DUMMY_CTX, params: {} }, next);
      client.setCredentials(second);
      await sent;
      expect(username()).toEqual(second.username);
      expect(next.mock.calls[0][0].params.Authorization).toEqual(
        `Bearer ${client.token}`,
      );
      await admin.close();
    });
  });

  describe("rotateAPIKey", () => {
    it("should give the key a new secret and keep the session", async () => {
      const owner = createTestClient().auth;
      const { token, key } = await owner.apiKeys.create({ name: "rotated" });
      const keyed = createTestAuthClient({ apiKey: token });
      await keyed.sessions.retrieve();
      const session = keyed.session?.key;
      const rotated = await keyed.rotateAPIKey();
      expect(rotated.key.key).toEqual(key.key);
      expect(rotated.token).not.toEqual(token);
      expect(rotated.key.name).toEqual("rotated");
      expect(rotated.key.subject).toEqual(key.subject);
      await keyed.sessions.retrieve();
      expect(keyed.session?.key).toEqual(session);
      await createTestAuthClient({ apiKey: token }).sessions.retrieve();
      await createTestAuthClient({ apiKey: rotated.token }).sessions.retrieve();
      const old = createTestAuthClient({ apiKey: token });
      await expect(old.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
      const again = await keyed.rotateAPIKey();
      expect(again.token).not.toEqual(rotated.token);
      await owner.apiKeys.delete(rotated.key.key);
    });

    it("should keep the token that the second rotation was sent with", async () => {
      const owner = createTestClient().auth;
      const { token } = await owner.apiKeys.create({ name: "rotated twice" });
      const keyed = createTestAuthClient({ apiKey: token });
      const second = await keyed.rotateAPIKey();
      const third = await keyed.rotateAPIKey();
      const first = createTestAuthClient({ apiKey: token });
      await expect(first.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
      await createTestAuthClient({ apiKey: second.token }).sessions.retrieve();
      await createTestAuthClient({ apiKey: third.token }).sessions.retrieve();
      await owner.apiKeys.delete(third.key.key);
    });

    it("should keep the lifetime of the old key", async () => {
      const owner = createTestClient().auth;
      const lifetime = TimeSpan.days(30);
      const { token, key: old } = await owner.apiKeys.create({
        name: "lifetime",
        expiry: { type: "lifetime", value: lifetime },
      });
      const keyed = createTestAuthClient({ apiKey: token });
      const { key } = await keyed.rotateAPIKey();
      expect(key.created.equals(old.created)).toBe(true);
      expect(key.expires.equals(key.rotated.add(lifetime))).toBe(true);
      await owner.apiKeys.delete(key.key);
    });

    it("should log in with the new token after a rotation", async () => {
      const owner = createTestClient().auth;
      const { token, key } = await owner.apiKeys.create({ name: "relogin" });
      const keyed = createTestAuthClient({ apiKey: token });
      await keyed.sessions.retrieve();
      const rotated = await keyed.rotateAPIKey();
      await keyed.sessions.delete(keyed.session?.key ?? "");
      await keyed.sessions.retrieve();
      expect(keyed.session?.credential).toEqual(key.key);
      const old = createTestAuthClient({ apiKey: token });
      await expect(old.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
      await createTestAuthClient({ apiKey: rotated.token }).sessions.retrieve();
      await owner.apiKeys.delete(key.key);
    });

    it("should refuse a session that logged in with a password", async () => {
      const owner = createTestClient().auth;
      await expect(owner.rotateAPIKey()).rejects.toThrow(ValidationError);
    });

    it("should stay logged out when a rotation answers after the logout", async () => {
      let answer = (): void => {};
      const answered = new Promise<void>((resolve) => (answer = resolve));
      const sent: string[] = [];
      const unary: UnaryClient = {
        use: () => {},
        send: async (target, _, __, resSchema) => {
          sent.push(target);
          const subject = { type: "user", key: uuid.create() };
          if (target !== "/auth/api-key/rotate")
            return resSchema.parse({
              token: "sys_token",
              session: {
                key: uuid.create(),
                subject,
                credential: uuid.create(),
                lastActive: 0,
              },
            });
          await answered;
          return resSchema.parse({
            token: "syk_new",
            key: {
              key: uuid.create(),
              subject,
              name: "r",
              created: 0,
              expires: 1,
              rotated: 0,
            },
          });
        },
      };
      const keyed = new auth.Client(unary, { apiKey: "syk_old" });
      const rotated = keyed.rotateAPIKey();
      await keyed.logOut();
      answer();
      await rotated;
      const ctx = { ...DUMMY_CTX, params: {} };
      await expect(keyed.middleware()(ctx, async () => ctx)).rejects.toThrow(
        MissingCredentialsError,
      );
      expect(sent).toEqual(["/auth/api-key/rotate"]);
    });

    it("should refuse a key that the client loads", async () => {
      const owner = createTestClient().auth;
      const { token, key } = await owner.apiKeys.create({ name: "loaded" });
      const keyed = createTestAuthClient({ loadAPIKey: async () => token });
      await expect(keyed.rotateAPIKey()).rejects.toThrow(ValidationError);
      await keyed.sessions.retrieve();
      expect(keyed.session?.credential).toEqual(key.key);
      await owner.apiKeys.delete(key.key);
    });
  });
});
