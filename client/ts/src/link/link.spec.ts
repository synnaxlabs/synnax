// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { runtime, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import type { access } from "@/access";
import type { auth } from "@/auth";
import type { channel } from "@/channel";
import {
  AccessDeniedError,
  InvalidTokenError,
  LinkDownError,
  NotFoundError,
  PathError,
  type Synnax,
  type SynnaxParams,
} from "@/index";
import { label } from "@/label";
import { link } from "@/link";
import { query } from "@/query";
import {
  createTestClient,
  createTestClientWithPolicy,
  createTestUser,
  expectLive,
  testCoreAddress,
  waitForStreamLive,
} from "@/testutil";
import { user } from "@/user";

const client = createTestClient();
const other = createTestClient();

describe("Link", () => {
  let secret: string;
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    ({ key: secret } = await client.secrets.create({
      name: uniqueName("Core A API key"),
      source: "stored",
      value: "key",
    }));
  });

  const create = async (name = uniqueName("Core A")): Promise<link.Link> =>
    await client.links.create({
      name,
      route: { type: "dial", address: { host: "core-a.example.com" } },
      secret,
    });

  describe("open", () => {
    // The test Core has a link to itself, so it is both the Core that passes the calls
    // of a person on and the linked Core.
    const target = testCoreAddress();
    let key: link.Key;
    let apiKey: auth.apiKey.Key;
    let visitor: user.User;
    const role = async (name: string): Promise<access.role.Key> => {
      const found = (await client.access.roles.retrieve({})).find(
        (r) => r.name === name,
      );
      if (found == null) throw new NotFoundError(`no role named ${name}`);
      return found.key;
    };
    beforeAll(async () => {
      ({ user: visitor } = await createTestUser(client, { role: await role("Owner") }));
      const created = await client.auth.apiKeys.create({
        name: "link",
        subject: user.resourceID(visitor.key),
      });
      apiKey = created.key.key;
      const stored = await client.secrets.create({
        name: uniqueName("Core A API key"),
        source: "stored",
        value: created.token,
      });
      ({ key } = await client.links.create({
        name: uniqueName("Core A"),
        route: {
          type: "dial",
          address: target,
          transport: { type: "plaintext" },
        },
        secret: stored.key,
      }));
      await vi.waitFor(
        async () => {
          const { status } = await client.links.retrieve({ key, includeStatus: true });
          expect(status?.message).toEqual("Connected");
        },
        { timeout: 10_000 },
      );
    });

    /** Opens the link with a client that logs in with params, and records its calls. */
    const open = async (params: Partial<SynnaxParams> = {}) => {
      const targets: string[] = [];
      const person = createTestClient({
        ...params,
        middleware: [
          ...(params.middleware ?? []),
          async (ctx, next) => {
            targets.push(ctx.target);
            return await next(ctx);
          },
        ],
      });
      const linked = await person.links.open(key);
      onTestFinished(async () => await linked.close());
      return {
        person,
        linked,
        calls: (path: string) =>
          targets.filter((t) => t.endsWith(`/link/${key}${path}`)).length,
      };
    };

    /** Makes one call that no cache answers. */
    const call = async (caller: Synnax): Promise<channel.Channel> =>
      await caller.channels.create({
        name: uniqueName("call"),
        dataType: "float32",
        virtual: true,
      });

    /** Ends each session that the Core opened for people on the linked Core. */
    const endSessions = async (): Promise<void> => {
      const sessions = await client.auth.sessions.retrieve([
        user.resourceID(visitor.key),
      ]);
      const passed = sessions.filter((s) => s.scope?.name?.includes(", through "));
      expect(passed.length).toBeGreaterThan(0);
      await client.auth.sessions.delete(...passed.map((s) => s.key));
    };

    it("should call the linked Core as the user of the link", async () => {
      const { linked } = await open();
      const { key: created, name } = await call(linked);
      await expect(client.channels.retrieve(created)).resolves.toMatchObject({ name });
      expect(linked.auth.subject).toEqual(user.resourceID(visitor.key));
    });

    it("should open a link by its name", async () => {
      const { name } = await client.links.retrieve({ key });
      const linked = await client.links.open(name);
      onTestFinished(async () => await linked.close());
      await expect(linked.links.retrieve({ key })).resolves.toMatchObject({ name });
    });

    it("should open the links of the linked Core", async () => {
      const { linked } = await open();
      const further = await linked.links.open(key);
      onTestFinished(async () => await further.close());
      const { key: created, name } = await call(further);
      await expect(client.channels.retrieve(created)).resolves.toMatchObject({ name });
    });

    it("should refuse a link that does not exist", async () => {
      await expect(client.links.open(uuid.create())).rejects.toThrow(NotFoundError);
    });

    it("should name the linked Core when it is off", async () => {
      const off = await client.links.create({
        name: uniqueName("Core A"),
        route: { type: "dial", address: { host: "127.0.0.1", port: 1 } },
        secret,
      });
      onTestFinished(async () => await client.links.delete(off.key));
      const linked = await client.links.open(off.key);
      onTestFinished(async () => await linked.close());
      const err: unknown = await call(linked).catch((e: unknown) => e);
      expect(LinkDownError.matchExact(err)).toBe(true);
      expect(err).toHaveProperty("message", expect.stringContaining(off.name));
    });

    describe("retrieveTraffic", () => {
      it("should tell the delay and the copies of a connected link", async () => {
        const traffic = (await client.links.retrieveTraffic()).find(
          (t) => t.link === key,
        );
        if (traffic == null) throw new Error("the link has no traffic");
        expect(traffic.delay.seconds).toBeGreaterThan(0);
        expect(traffic.delay.seconds).toBeLessThan(2);
        expect(traffic.sent.valueOf()).toEqual(0);
        expect(traffic.received.valueOf()).toEqual(0);
      });

      it("should leave out a link that is not connected", async () => {
        const off = await client.links.create({
          name: uniqueName("Core A"),
          route: { type: "dial", address: { host: "127.0.0.1", port: 1 } },
          secret,
        });
        onTestFinished(async () => await client.links.delete(off.key));
        const links = (await client.links.retrieveTraffic()).map((t) => t.link);
        expect(links).toContain(key);
        expect(links).not.toContain(off.key);
      });

      it("should leave out a link that the caller cannot retrieve", async () => {
        const stranger = await createTestClientWithPolicy(client, {
          name: "labels",
          objects: [label.TYPE_RESOURCE_ID],
          actions: ["retrieve"],
        });
        expect(await stranger.links.retrieveTraffic()).toEqual([]);
      });
    });

    describe("backups", () => {
      it("should set, change, and clear how a link keeps backups", async () => {
        const { key } = await create();
        onTestFinished(async () => await client.links.delete(key));
        const set = async (path: string[], value: unknown) => {
          await client.links.dispatch(key, link.set({ path, value }));
          return (await client.links.retrieve({ key })).backups;
        };
        const backups = link.backupsZ.parse({ keep: 1 });
        await expect(set(["backups"], backups)).resolves.toEqual(backups);
        await expect(set(["backups", "keep"], 3)).resolves.toEqual({
          ...backups,
          keep: 3,
        });
        await expect(
          createTestClient().links.retrieve({ key }),
        ).resolves.toHaveProperty("backups.keep", 3);
        await expect(set(["backups", "keep"], 0)).rejects.toSatisfy(PathError.matches);
        await expect(set(["backups"], null)).resolves.toBeUndefined();
      });

      it("should list, download, and delete the backups of a linked Core", async () => {
        const { name } = await client.links.retrieve({ key });
        const ofLink = async (caller: Synnax): Promise<link.backup.Backup[]> =>
          (await caller.links.backups.retrieve()).filter((b) => b.name === name);
        const stop = async () =>
          await client.links.dispatch(key, link.remove({ key: "backups" }));
        onTestFinished(async () => {
          await stop();
          await client.links.backups.delete(await ofLink(client));
        });
        await client.links.dispatch(
          key,
          link.set({ path: ["backups"], value: link.backupsZ.parse({ keep: 1 }) }),
        );
        const [stored] = await vi.waitFor(
          async () => {
            const backups = await ofLink(client);
            expect(backups).toHaveLength(1);
            return backups;
          },
          { timeout: 10_000 },
        );
        const { linked } = await open();
        await expect(ofLink(linked)).resolves.toEqual([stored]);
        await expect(linked.links.backups.download(stored)).rejects.toThrow(
          AccessDeniedError,
        );

        const stream = await client.links.backups.download(stored);
        const archive = new Uint8Array(await new Response(stream).arrayBuffer());
        expect(archive.byteLength).toEqual(Number(stored.size.valueOf()));
        // The first field of a tar archive is the name of its first entry.
        expect(new TextDecoder().decode(archive.slice(0, 3))).toBe("kv/");

        await stop();
        await client.links.backups.delete(stored);
        await expect(ofLink(client)).resolves.toEqual([]);
        await expect(client.links.backups.download(stored)).rejects.toThrow(
          NotFoundError,
        );
      });
    });

    it("should let an operator write and stream samples", async () => {
      const operator = await createTestUser(client, { role: await role("Operator") });
      const { linked } = await open(operator);
      const channel = await client.channels.create({
        name: uniqueName("virtual"),
        dataType: "float32",
        virtual: true,
      });
      const streamer = await linked.openStreamer(channel.key);
      onTestFinished(() => streamer.close());
      const writer = await linked.openWriter(channel.key);
      onTestFinished(async () => await writer.close());
      await writer.write(channel.key, new Float32Array([1, 2]));
      const frame = await streamer.read();
      expect(Array.from(frame.get(channel.key))).toEqual([1, 2]);
    });

    it("should give a viewer no more than its role on this Core", async () => {
      const viewer = await createTestUser(client, { role: await role("Viewer") });
      const { linked } = await open(viewer);
      const { key: created, name } = await call(client);
      await expect(linked.channels.retrieve(created)).resolves.toMatchObject({ name });
      await expect(call(linked)).rejects.toThrow(AccessDeniedError);
    });

    it("should end no session when the linked client logs out", async () => {
      const { linked, calls } = await open();
      await call(linked);
      await linked.auth.logOut();
      expect(calls("/auth/session/delete")).toEqual(0);
      await expect(call(linked)).resolves.toBeDefined();
    });

    it("should keep the login of the client when it closes", async () => {
      const { person, linked } = await open();
      await call(linked);
      await linked.close();
      const session = person.auth.session?.key;
      await person.auth.renew();
      expect(person.auth.session?.key).toEqual(session);
    });

    /** Opens a session of root for a client that is made later. */
    const logIn = async (): Promise<string> => {
      const first = createTestClient({ sessionPersistent: true });
      await first.auth.sessions.retrieve();
      const { token } = first.auth;
      if (token == null) throw new Error("the client has no session");
      return token;
    };

    /** Sends a call through the link, and returns the body of its one answer. */
    const post = async (
      path: string,
      token: string,
      body: unknown,
      headers: Record<string, string> = {},
    ): Promise<unknown> => {
      const res = await fetch(
        `http://${target.host}:${target.port}/api/v1/link/${key}${path}`,
        {
          method: "POST",
          headers: {
            Authorization: `Bearer ${token}`,
            "Content-Type": "application/json",
            ...headers,
          },
          body: JSON.stringify(body),
        },
      );
      return await res.json();
    };

    it("should act once on a call sent again with its idempotency key", async () => {
      const token = await logIn();
      const name = uniqueName("once");
      const body = { labels: [{ name, color: { type: "fixed", value: "#000000" } }] };
      const send = async (headers?: Record<string, string>) =>
        await post("/label/create", token, body, headers);
      const keyed = { "Idempotency-Key": `"${uuid.create()}"` };
      const first = await send(keyed);
      expect(first).toMatchObject({ labels: [{ name }] });
      await expect(send(keyed)).resolves.toEqual(first);
      // A retry can also come in a new session on the linked Core.
      await endSessions();
      await expect(send(keyed)).resolves.toMatchObject({
        type: InvalidTokenError.TYPE,
      });
      await expect(send(keyed)).resolves.toEqual(first);
      // The name of a label is unique, so a second create fails.
      await expect(send()).resolves.toMatchObject({
        type: expect.stringContaining("validation"),
      });
    });

    it("should pass no call with the token of a person who logged out", async () => {
      const token = await logIn();
      const { person } = await open({
        username: undefined,
        password: undefined,
        token,
      });
      const create = async (name: string): Promise<unknown> =>
        await post("/channel/create", token, {
          channels: [{ name, data_type: "float64", virtual: true }],
        });
      const [before, after] = [uniqueName("before"), uniqueName("after")];
      await expect(create(before)).resolves.toMatchObject({
        channels: [{ name: before }],
      });
      const session = person.auth.session?.key;
      if (session == null) throw new Error("the person has no session");
      await client.auth.sessions.delete(session);
      // The person ended the session on this Core, so its client gets the reason.
      await expect(create(after)).resolves.toMatchObject({
        type: `${InvalidTokenError.TYPE}.session_revoked`,
      });
      // The linked Core still holds the session of the person, and got no call.
      await expect(client.channels.retrieve(after)).rejects.toThrow(NotFoundError);
    });

    /**
     * Starts a server that passes each request on to the Core with what a browser adds
     * on its own: the session cookie, and the origin of the page. It closes when the
     * test ends.
     * @returns the port of the server.
     */
    const startBrowser = async (token: string): Promise<number> => {
      // Imported here so that the spec loads in a browser.
      const { connect, createServer } = await import("node:net");
      let port = 0;
      const addHeaders = (chunk: Buffer): Buffer =>
        Buffer.from(
          chunk
            .toString("latin1")
            .replace(
              /^[A-Z]+ \S+ HTTP\/1\.1\r\n/,
              `$&Cookie: synnax-session-${port}=${token}\r\n` +
                `Origin: http://localhost:${port}\r\n`,
            ),
          "latin1",
        );
      const server = createServer((page) => {
        const core = connect(target.port, target.host);
        page.on("data", (chunk) => core.write(addHeaders(Buffer.from(chunk))));
        core.pipe(page);
        const destroy = () => {
          page.destroy();
          core.destroy();
        };
        for (const socket of [page, core]) socket.on("error", destroy);
        for (const socket of [page, core]) socket.on("close", destroy);
      });
      await new Promise<void>((resolve) => {
        server.listen(0, "localhost", resolve);
      });
      onTestFinished(() => {
        server.close();
      });
      const address = server.address();
      if (address == null || typeof address === "string")
        throw new Error("the server has no port");
      ({ port } = address);
      return port;
    };

    const persons: {
      login: string;
      nodeOnly?: boolean;
      resume: () => Promise<Partial<SynnaxParams>>;
    }[] = [
      { login: "a password", resume: async () => ({}) },
      {
        login: "a saved token",
        resume: async () => ({
          username: undefined,
          password: undefined,
          token: await logIn(),
        }),
      },
      {
        login: "a cookie",
        nodeOnly: true,
        resume: async () => ({
          host: "localhost",
          port: await startBrowser(await logIn()),
          username: undefined,
          password: undefined,
          sessionCookie: true,
        }),
      },
    ];

    const runnable = persons.filter(
      ({ nodeOnly }) => nodeOnly !== true || runtime.RUNTIME === "node",
    );
    describe.each(runnable)("for a person with $login", ({ resume }) => {
      it("should send a call twice when the linked Core ends its session", async () => {
        const { person, linked, calls } = await open(await resume());
        await call(linked);
        const session = person.auth.session?.key;
        let most = 0;
        // The client also makes calls of its own, and one of them can be the first that
        // the linked Core refuses.
        await vi.waitFor(async () => {
          await endSessions();
          const before = calls("/channel/create");
          await call(linked);
          const tries = calls("/channel/create") - before;
          most = Math.max(most, tries);
          expect(tries).toBeGreaterThan(1);
        });
        expect(most).toEqual(2);
        await person.auth.renew();
        expect(person.auth.session?.key).toEqual(session);
      });

      it("should send each of ten calls at once at most twice", async () => {
        const { person, linked, calls } = await open(await resume());
        await call(linked);
        const session = person.auth.session?.key;
        await endSessions();
        const before = calls("/channel/create");
        await Promise.all(Array.from({ length: 10 }, async () => await call(linked)));
        expect(calls("/channel/create") - before).toBeLessThanOrEqual(20);
        await person.auth.renew();
        expect(person.auth.session?.key).toEqual(session);
      });

      it("should open a stream after the linked Core ends its session", async () => {
        const { person, linked } = await open(await resume());
        await call(linked);
        const session = person.auth.session?.key;
        await endSessions();
        const channel = await client.channels.create({
          name: uniqueName("virtual"),
          dataType: "float32",
          virtual: true,
        });
        const streamer = await linked.openStreamer(channel.key);
        streamer.close();
        await person.auth.renew();
        expect(person.auth.session?.key).toEqual(session);
      });

      it("should open a link whose last session ended", async () => {
        const params = await resume();
        const { person, linked } = await open(params);
        await call(linked);
        await endSessions();
        const again = await person.links.open(key);
        onTestFinished(async () => await again.close());
        await expect(call(again)).resolves.toBeDefined();
      });
    });

    it("should keep the linked client working when the linked Core revokes its session", async () => {
      const { person, linked } = await open();
      await call(linked);
      const session = person.auth.session?.key;
      await endSessions();
      await expect(call(linked)).resolves.toBeDefined();

      const channel = await client.channels.create({
        name: uniqueName("virtual"),
        dataType: "float32",
        virtual: true,
      });
      await endSessions();
      const streamer = await linked.openStreamer(channel.key);
      onTestFinished(() => streamer.close());
      const writer = await client.openWriter(channel.key);
      onTestFinished(async () => await writer.close());
      await writer.write(channel.key, new Float32Array([1, 2]));
      const frame = await streamer.read();
      expect(Array.from(frame.get(channel.key))).toEqual([1, 2]);

      await person.auth.renew();
      expect(person.auth.session?.key).toEqual(session);
    });

    it("should go on after the session of a person with an API key is revoked", async () => {
      const created = await client.auth.apiKeys.create({ name: uniqueName("person") });
      onTestFinished(async () => await client.auth.apiKeys.delete(created.key.key));
      const { person, linked } = await open({
        username: undefined,
        password: undefined,
        apiKey: created.token,
      });
      await call(linked);
      const session = person.auth.session?.key;
      if (session == null) throw new Error("the person has no session");
      await client.auth.sessions.delete(session);
      await expect(call(linked)).resolves.toBeDefined();
      expect(person.auth.session?.key).toBeDefined();
      expect(person.auth.session?.key).not.toEqual(session);
    });

    it("should go on when the user of the link is disabled and enabled again", async () => {
      const { person, linked } = await open();
      await call(linked);
      const session = person.auth.session?.key;
      const { name } = await client.links.retrieve(key);
      onTestFinished(async () => await client.users.setDisabled(visitor.key, false));
      await client.users.setDisabled(visitor.key, true);
      await vi.waitFor(
        async () => {
          const { status } = await client.links.retrieve({ key, includeStatus: true });
          expect(status?.description).toEqual(
            `The user of this link is disabled on ${name}. This link opens again on ` +
              "its own when the user is enabled.",
          );
        },
        { timeout: 20_000 },
      );
      await expect(call(linked)).rejects.toThrow(LinkDownError);
      await client.users.setDisabled(visitor.key, false);
      await vi.waitFor(async () => await call(linked), { timeout: 30_000 });
      // Nothing of this ends the login of the person on this Core.
      await person.auth.renew();
      expect(person.auth.session?.key).toEqual(session);
    }, 60_000);

    it("should keep the person logged in when the key of the link is deleted", async () => {
      const { person, linked } = await open();
      await call(linked);
      const session = person.auth.session?.key;
      await client.auth.apiKeys.delete(apiKey);
      // A call that is on its way when the link ends fails with another error.
      await vi.waitFor(async () => {
        await expect(call(linked)).rejects.toThrow("the link is down");
      });
      await person.auth.renew();
      expect(person.auth.session?.key).toEqual(session);
    });
  });

  describe("create", () => {
    it("should store a link with its defaults and a status", async () => {
      const created = await create();
      expect(created.route).toEqual({
        type: "dial",
        address: { host: "core-a.example.com" },
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
      });
      const { status, ...stored } = await client.links.retrieve({
        key: created.key,
        includeStatus: true,
      });
      expect(stored).toEqual(created);
      // The Core tries the link at once, so its first try can end before the retrieve.
      expect(["Connecting", "Not connected"]).toContain(status?.message);
      expect(status?.details).toEqual({
        link: created.key,
        state: expect.stringMatching(/^(connecting|disconnected)$/),
      });
    });

    it("should refuse a secret that does not exist", async () => {
      await expect(
        client.links.create({
          name: uniqueName("Core A"),
          route: { type: "dial", address: { host: "core-a.example.com" } },
          secret: uuid.create(),
        }),
      ).rejects.toThrow("does not exist");
    });
  });

  it("should apply actions to the stored and the cached link", async () => {
    const { key } = await create();
    const name = uniqueName("Core C");
    await client.links.dispatch(key, link.set({ path: ["name"], value: name }));
    expect(expectLive(client.links.watch(key).getCached()).name).toEqual(name);
    // A new client has nothing in its cache, so it shows what the Core stored.
    expect((await createTestClient().links.retrieve({ key })).name).toEqual(name);
  });

  it("should find a link by a handle that an action changed", async () => {
    const { key } = await create();
    const handle = uniqueName("core_c")
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "_");
    await client.links.dispatch(key, link.set({ path: ["handle"], value: handle }));
    expect(expectLive(client.links.watch(key).getCached()).handle).toEqual(handle);
    const found = await createTestClient().links.retrieve({ handle });
    expect(found.map((l) => l.key)).toEqual([key]);
  });

  it("should delete a link", async () => {
    const { key } = await create();
    await client.links.delete(key);
    await expect(client.links.retrieve({ key })).rejects.toThrow(NotFoundError);
  });

  it("should show a change that another client makes", async () => {
    const { key } = await create();
    onTestFinished(client.links.watch(key).onChange(() => {}));
    await waitForStreamLive(client.connection);
    const name = uniqueName("Core C");
    await other.links.dispatch(key, link.set({ path: ["name"], value: name }));
    await expect
      .poll(() => {
        const cached = client.links.watch(key).getCached();
        return query.isLive(cached) ? cached.name : undefined;
      })
      .toEqual(name);
  });
});
