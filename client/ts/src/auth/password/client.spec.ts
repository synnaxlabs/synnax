// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Context } from "@synnaxlabs/freighter";
import { errors, id, url, uuid, zod } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { assert, describe, expect, it, vi } from "vitest";

import { auth } from "@/auth";
import { password } from "@/auth/password";
import {
  ExpiredTokenError,
  InvalidCredentialsError,
  InvalidTokenError,
  NotFoundError,
  PasswordExistsError,
  RepeatedUsernameError,
  ValidationError,
} from "@/index";
import {
  createEmptyRole,
  createTestAuthClient,
  createTestClient,
  createTestClientAs,
  createTestUser,
  TEST_CREDENTIALS,
  testClientParams,
} from "@/testutil";
import { Transport } from "@/transport";
import { user } from "@/user";

/** @returns an auth client on its own transport that logs in as username. */
const createAuth = (username: string) => {
  const { host, port } = testClientParams();
  const transport = new Transport({
    url: new url.URL({ host, port: Number(port) }),
    insecure: true,
  });
  const client = new auth.Client(transport.unary, {
    credentials: { username, password: "the-old-password" },
  });
  transport.use(client.middleware());
  return { transport, client };
};

describe("password", () => {
  describe("set", () => {
    const createUser = async () => {
      const username = `set-password-${id.create()}`;
      const admin = createTestClient();
      const { key: role } = await createEmptyRole(admin);
      const u = await createTestUser(admin, {
        role,
        username,
        password: "the-old-password",
        name: "Set Password",
      });
      return { username, subject: user.resourceID(u.user.key) };
    };

    it("should let an owner set another user's password", async () => {
      const { username, subject } = await createUser();
      const owner = createTestAuthClient({ credentials: TEST_CREDENTIALS });
      await owner.passwords.set({ subject, password: "the-new-password" });
      await createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      }).sessions.retrieve();
      await expect(
        createTestAuthClient({
          credentials: { username, password: "the-old-password" },
        }).sessions.retrieve(),
      ).rejects.toThrow(InvalidCredentialsError);
    });

    it.each([
      ["short", "a".repeat(14), "Password must be at least 15 characters long"],
      ["long", "a".repeat(257), "Password must be at most 256 characters long"],
    ])("should refuse a %s password and never show it", async (_, value, message) => {
      const err = await createTestClient()
        .auth.passwords.set({ password: value, currentPassword: "p" })
        .catch((e: unknown) => e);
      const { message: text } = errors.fromUnknown(err);
      expect(text).toContain(message);
      expect(text).not.toContain(value);
    });

    it.each(["a".repeat(14), "a".repeat(257)])(
      "should refuse a first password outside the limits",
      async (value) => {
        const { passwords } = createTestClient().auth;
        await expect(
          passwords.create({ username: id.create(), password: value }),
        ).rejects.toThrow(/Password must be at (least 15|most 256) characters long/);
      },
    );

    it("should name the field of a common password that the Core refuses", async () => {
      const { subject } = await createUser();
      const err = await createTestClient()
        .auth.passwords.set({ subject, password: "ManchesterUnited" })
        .catch((e: unknown) => e);
      expect(ValidationError.matches(err)).toBe(true);
      expect(errors.fromUnknown(err).message).toContain("password: is too common");
    });

    it("should switch to a new session when setting its own password", async () => {
      const { username } = await createUser();
      const successes: string[] = [];
      const self = createTestAuthClient(
        { credentials: { username, password: "the-old-password" } },
        { onSuccess: (key) => successes.push(key) },
      );
      await expect(
        self.passwords.set({ password: "the-new-password" }),
      ).rejects.toThrow("password: required");
      await self.sessions.retrieve();
      const old = self.session?.key;
      const before = successes.length;
      await self.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      expect(successes).toHaveLength(before + 1);
      expect(self.session?.key).toBeDefined();
      expect(successes.at(-1)).toEqual(self.session?.key);
      expect(self.session?.key).not.toEqual(old);
      const sessions = await self.sessions.retrieve();
      expect(sessions.map((s) => s.key)).not.toContain(old);
      await createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      }).sessions.retrieve();
    });

    it("should end the replacement session when released", async () => {
      const { username } = await createUser();
      const self = createTestAuthClient({
        credentials: { username, password: "the-old-password" },
      });
      await self.sessions.retrieve();
      await self.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      const replacement = self.session?.key;
      expect(replacement).toBeDefined();
      await self.release();
      const observer = createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      });
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).not.toContain(replacement);
    });

    it("should keep new credentials set while a password change runs", async () => {
      const first = await createUser();
      const second = await createUser();
      const client = createTestAuthClient({
        credentials: { username: first.username, password: "the-old-password" },
      });
      await client.sessions.retrieve();
      const change = client.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      client.setCredentials({
        username: second.username,
        password: "the-old-password",
      });
      await change;
      await client.sessions.retrieve();
      expect(client.subject?.key).toEqual(second.subject.key);
      const observer = createTestAuthClient({
        credentials: { username: first.username, password: "the-new-password" },
      });
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).toEqual([observer.session?.key]);
    });

    it("should resolve a late password change when its cleanup fails", async () => {
      const first = await createUser();
      const second = await createUser();
      const { transport, client } = createAuth(first.username);
      let failDelete = false;
      transport.use(async (ctx, next) => {
        if (failDelete && ctx.target.endsWith("/auth/session/delete"))
          throw new Error("unreachable");
        return await next(ctx);
      });
      await client.sessions.retrieve();
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      failDelete = true;
      const change = client.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      client.setCredentials({
        username: second.username,
        password: "the-old-password",
      });
      await expect(change).resolves.toBeUndefined();
      expect(warn).toHaveBeenCalledWith(
        "failed to end the session of a late password change",
        expect.objectContaining({ message: "unreachable" }),
      );
      warn.mockRestore();
      failDelete = false;
      await createTestAuthClient({
        credentials: { username: first.username, password: "the-new-password" },
      }).sessions.retrieve();
    });

    it("should keep working after a resumed client sets its own password", async () => {
      const { username } = await createUser();
      const opener = createTestAuthClient({
        credentials: { username, password: "the-old-password" },
      });
      await opener.sessions.retrieve();
      const token = opener.token;
      if (token == null) throw new Error("no token");
      const resumed = createTestAuthClient({ token });
      await resumed.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      expect(resumed.token).not.toEqual(token);
      await resumed.sessions.retrieve();
      await expect(opener.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
    });

    it("should keep and own its new session when a login on the old one fails late", async () => {
      const { username } = await createUser();
      const { transport, client: self } = createAuth(username);
      // Once armed, the responses to the password change and to the next login wait for
      // the spec to release them.
      const createGate = (target: string) => ({
        target,
        responded: Promise.withResolvers<void>(),
        released: Promise.withResolvers<void>(),
      });
      const set = createGate("/auth/password/set");
      const login = createGate("/auth/session/create");
      const gates = [set, login];
      let armed = false;
      transport.use(async (ctx, next) => {
        const gate = gates.find((g) => armed && ctx.target.endsWith(g.target));
        if (gate == null) return await next(ctx);
        try {
          return await next(ctx);
        } finally {
          gate.responded.resolve();
          await gate.released.promise;
        }
      });
      await self.sessions.retrieve();
      const old = self.session?.key;
      armed = true;
      const change = self.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      await set.responded.promise;
      // a request whose session timed out logs in again
      const ctx: Context = {
        target: "test",
        role: "client",
        protocol: "http",
        params: {},
      };
      let calls = 0;
      const reopen = self.middleware()(ctx, async (c) => {
        calls += 1;
        if (calls === 1) throw new ExpiredTokenError();
        return c;
      });
      await login.responded.promise;
      set.released.resolve();
      await change;
      const replacement = self.session?.key;
      expect(replacement).toBeDefined();
      expect(replacement).not.toEqual(old);
      login.released.resolve();
      await reopen;
      expect(self.session?.key).toEqual(replacement);
      await self.release();
      const observer = createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      });
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).not.toContain(replacement);
    });

    it("should wait for its own password change when the Core ended the old session", async () => {
      const { username } = await createUser();
      const { transport, client: self } = createAuth(username);
      const responded = Promise.withResolvers<void>();
      const released = Promise.withResolvers<void>();
      let logins = 0;
      transport.use(async (ctx, next) => {
        if (ctx.target.endsWith("/auth/session/create")) logins++;
        if (!ctx.target.endsWith("/auth/password/set")) return await next(ctx);
        try {
          return await next(ctx);
        } finally {
          responded.resolve();
          await released.promise;
        }
      });
      await self.sessions.retrieve();
      const old = self.token;
      const change = self.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      await responded.promise;
      const refused = Promise.withResolvers<void>();
      const ctx: Context = {
        target: "test",
        role: "client",
        protocol: "http",
        params: {},
      };
      const tokens: unknown[] = [];
      const late = self.middleware()(ctx, async (c) => {
        tokens.push(c.params.Authorization);
        if (tokens.length > 1) return c;
        refused.resolve();
        throw new InvalidTokenError();
      });
      await refused.promise;
      released.resolve();
      await change;
      await late;
      expect(tokens).toEqual([`Bearer ${old}`, `Bearer ${self.token}`]);
      expect(logins).toBe(1);
      await self.sessions.retrieve();
    });

    it("should stay logged out when a password change answers after a logout", async () => {
      const { username } = await createUser();
      const { transport, client: self } = createAuth(username);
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
      await self.sessions.retrieve();
      const change = self.passwords.set({
        password: "the-new-password",
        currentPassword: "the-old-password",
      });
      await responded.promise;
      await self.logOut();
      released.resolve();
      await change;
      expect(self.authenticated).toBe(false);
      await expect(self.sessions.retrieve()).rejects.toThrow(
        "no credentials, API key, token, or cookie",
      );
      const observer = createTestAuthClient({
        credentials: { username, password: "the-new-password" },
      });
      const sessions = await observer.sessions.retrieve();
      expect(sessions.map((s) => s.key)).toEqual([observer.session?.key]);
    });

    it("should keep the owner's session when setting another's password", async () => {
      const { subject } = await createUser();
      const owner = createTestAuthClient({ credentials: TEST_CREDENTIALS });
      await owner.sessions.retrieve();
      const before = owner.session?.key;
      await owner.passwords.set({ subject, password: "the-new-password" });
      expect(owner.session?.key).toEqual(before);
    });
  });

  describe("create", () => {
    it("should not show the password when it refuses the username", async () => {
      const client = createTestClient();
      const err = await client.auth.passwords
        .create({ username: "bad name", password: "made-up-password" })
        .catch(errors.fromUnknown);
      assert(err instanceof zod.ParseError);
      expect(err.message).toContain("Username must not contain spaces");
      const text = JSON.stringify([err.message, err.input, err.toStatus()]);
      expect(text).toContain("bad name");
      expect(text).not.toContain("made-up-password");
      expect(errors.encode(err).data).not.toContain("made-up-password");
    });

    it("should refuse a user that already has a password", async () => {
      const client = createTestClient();
      await expect(
        client.auth.passwords.create({
          username: id.create(),
          password: "synnax-password",
        }),
      ).rejects.toThrow(PasswordExistsError);
    });

    it("should let an owner give a new user its first password", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const u = await owner.users.create({ name: "first password", role });
      const username = id.create();
      await owner.auth.passwords.create({
        subject: user.resourceID(u.key),
        username,
        password: "the-first-password",
      });
      const client = createTestAuthClient({
        credentials: { username, password: "the-first-password" },
      });
      await client.sessions.retrieve();
      expect(client.subject?.key).toEqual(u.key);
    });

    it("should refuse a username another user holds", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { username } = await createTestUser(owner, { role });
      const u = await owner.users.create({ name: "repeated username", role });
      await expect(
        owner.auth.passwords.create({
          subject: user.resourceID(u.key),
          username,
          password: "synnax-password",
        }),
      ).rejects.toThrow(RepeatedUsernameError);
    });
  });

  describe("retrieve", () => {
    it("should retrieve the caller's own password by default", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const {
        user: u,
        username,
        password: secret,
      } = await createTestUser(owner, {
        role,
      });
      const client = createTestClientAs(username, secret);
      const passwords = await client.auth.passwords.retrieve();
      expect(passwords).toEqual([
        { key: expect.any(String), subject: user.resourceID(u.key), username },
      ]);
    });

    it("should retrieve a password by its username", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const { user: u, username } = await createTestUser(client, { role });
      const passwords = await client.auth.passwords.retrieve({ usernames: [username] });
      expect(passwords).toEqual([
        { key: expect.any(String), subject: user.resourceID(u.key), username },
      ]);
    });

    it("should retrieve a password by its subject", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const { user: u, username } = await createTestUser(client, { role });
      const subject = user.resourceID(u.key);
      const passwords = await client.auth.passwords.retrieve({ subjects: [subject] });
      expect(passwords).toEqual([{ key: expect.any(String), subject, username }]);
    });

    it("should ignore an unknown username", async () => {
      const client = createTestClient();
      const { key: role } = await createEmptyRole(client);
      const { user: u, username } = await createTestUser(client, { role });
      const passwords = await client.auth.passwords.retrieve({
        usernames: [username, id.create()],
      });
      expect(passwords).toEqual([
        { key: expect.any(String), subject: user.resourceID(u.key), username },
      ]);
    });
  });

  describe("dispatch", () => {
    it("should let an owner change another user's username", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { user: u, password: secret } = await createTestUser(owner, { role });
      const p = mustAt(
        await owner.auth.passwords.retrieve({
          subjects: [user.resourceID(u.key)],
        }),
        0,
      );
      const username = id.create();
      await owner.auth.passwords.dispatch(p.key, password.setUsername({ username }));
      const client = createTestAuthClient({
        credentials: { username, password: secret },
      });
      await client.sessions.retrieve();
      expect(client.subject?.key).toEqual(u.key);
    });

    it("should let a user change its own username and log in again", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const {
        user: u,
        username: old,
        password: secret,
      } = await createTestUser(owner, { role });
      // a self-rename needs update on the user, as any rename does
      await owner.access.policies.create({
        name: `self rename ${id.create()}`,
        role,
        objects: [user.resourceID(u.key)],
        actions: ["update"],
      });
      const client = createTestAuthClient({
        credentials: { username: old, password: secret },
      });
      const p = mustAt(await client.passwords.retrieve(), 0);
      const username = id.create();
      await client.passwords.dispatch(p.key, password.setUsername({ username }));
      const key = client.session?.key;
      if (key == null) throw new Error("no session");
      await client.sessions.delete(key);
      const renamed = mustAt(await client.passwords.retrieve(), 0);
      expect(renamed.username).toEqual(username);
      expect(client.session?.key).not.toEqual(key);
    });

    it("should refuse a username another user holds", async () => {
      const owner = createTestClient();
      const { key: role } = await createEmptyRole(owner);
      const { username } = await createTestUser(owner, { role });
      const { user: u } = await createTestUser(owner, { role });
      const p = mustAt(
        await owner.auth.passwords.retrieve({
          subjects: [user.resourceID(u.key)],
        }),
        0,
      );
      await expect(
        owner.auth.passwords.dispatch(p.key, password.setUsername({ username })),
      ).rejects.toThrow(RepeatedUsernameError);
    });

    it("should refuse an unknown password", async () => {
      const owner = createTestClient();
      await expect(
        owner.auth.passwords.dispatch(
          uuid.create(),
          password.setUsername({ username: id.create() }),
        ),
      ).rejects.toThrow(NotFoundError);
    });
  });
});
