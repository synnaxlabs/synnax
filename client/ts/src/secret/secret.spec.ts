// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Timeout, type UnaryClient } from "@synnaxlabs/freighter";
import {
  id,
  observe,
  scheduler,
  Series,
  sleep,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { framer } from "@/framer";
import { NotFoundError, PathError, ValidationError } from "@/index";
import { query } from "@/query";
import { rack } from "@/rack";
import { secret } from "@/secret";
import { movedUsesOf, usesOf } from "@/secret/testutil";
import { task } from "@/task";
import {
  CERTIFICATE,
  countRequests,
  createTestClient,
  expectDeleted,
  expectLive,
  expectUsesFetchOnlyOnMatch,
  holdRequests,
  holdResponses,
  PushStreamer,
  RECONCILE_RETRY,
  requestsTo,
  spyOnSend,
  waitForEarlierChanges,
  waitForStreamLive,
} from "@/testutil";

const { pem: PEM, privateKeyPem: PRIVATE_KEY } = CERTIFICATE;

// Reads the time of the fake timers, so specs that drive the cache's grace leave the
// global clock real for the connectivity checks of the live clients.
const clock = (): TimeStamp => {
  const mocked = vi.getMockedSystemTime();
  return mocked == null ? TimeStamp.now() : new TimeStamp(mocked);
};

interface Request {
  where?: { key?: { eq?: secret.Key; in?: secret.Key[] } };
  includeUses?: boolean;
  secrets?: Array<{ key: secret.Key; name: string }>;
  command?: { args?: unknown };
}

/**
 * Creates a secret client on a fake transport and a pushed change stream. Each secret
 * that the transport returns has the uses of `core.usesOf`. A retrieve that asks for
 * uses waits in `core.held` while `core.holding` is set, then throws `core.failure` if
 * set. A create waits for `core.create`. A grant create puts its command args in
 * `core.grantArgs`. A retrieve that selects by no key is a list
 * fetch: it counts in `listFetches` and returns no secrets. The cache reports errors to
 * `errors`, and a spec fails on each error that it does not take out. With `closed`,
 * the stream opens only once `open` is called. With `streamless`, the cache has no
 * stream, as a client with no cache has.
 * @returns the client, the fake Core, the keys of each retrieve that asks for uses, and
 * functions that push a frame, send one reference change that names keys, drop the
 * stream and wait for the reconnect, open a closed stream, and close the cache.
 */
const createFakeSecrets = async ({
  recordCap,
  closed = false,
  streamless = false,
}: { recordCap?: number; closed?: boolean; streamless?: boolean } = {}) => {
  const usesRequests: secret.Key[][] = [];
  const listFetches = { count: 0 };
  // The keys of the secrets that each create request names, in order.
  const createKeys: string[] = [];
  // A spec takes the errors it expects, so any other error fails it.
  const errors: Error[] = [];
  onTestFinished(() => expect(errors).toEqual([]));
  const core = {
    usesOf,
    holding: false,
    held: [] as Array<() => void>,
    create: Promise.resolve(),
    failure: undefined as Error | undefined,
    grantArgs: [] as unknown[],
  };
  const send = async (target: string, req: Request, _: z.ZodType, res: z.ZodType) => {
    if (target === "/secret/create") {
      (req.secrets ?? []).forEach(({ key }) => createKeys.push(key));
      await core.create;
      return res.parse({
        secrets: (req.secrets ?? []).map(({ key, name }) => ({
          key,
          name,
          source: "stored",
          updated: 0,
        })),
      });
    }
    if (target === "/secret/delete") return res.parse({});
    if (target === "/secret/grant/create") {
      core.grantArgs.push(req.command?.args);
      return res.parse({ grant: uuid.create() });
    }
    if (target !== "/secret/retrieve")
      throw new Error(`unexpected request to ${target}`);
    if (req.where?.key == null) {
      listFetches.count++;
      return res.parse({ secrets: [] });
    }
    const { eq, in: keys = eq == null ? [] : [eq] } = req.where.key;
    if (req.includeUses === true) usesRequests.push(keys);
    const reply = res.parse({
      secrets: keys.map((key) => ({
        key,
        name: key,
        source: "stored",
        updated: 0,
        ...(req.includeUses === true && { uses: core.usesOf(key) }),
      })),
    });
    if (req.includeUses === true && core.holding)
      await new Promise<void>((resolve) => core.held.push(resolve));
    if (req.includeUses === true && core.failure != null) throw core.failure;
    return reply;
  };
  const unary = { use: () => {}, send } as unknown as UnaryClient;
  const streams = { current: new PushStreamer() };
  const gate = Promise.withResolvers<void>();
  if (!closed) gate.resolve();
  let onMissed: (() => void) | undefined;
  const cache = new query.Cache({
    openStreamer: streamless
      ? null
      : async (config) => {
          if (typeof config === "object" && "onMissed" in config)
            onMissed = config.onMissed;
          await gate.promise;
          return streams.current;
        },
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: (error) => errors.push(error),
    recordCap,
    clock,
  });
  onTestFinished(async () => await cache.close());
  const secrets = new secret.Client({ unary, cache });
  if (!closed) await cache.ensureStreaming();
  const open = async (): Promise<void> => {
    gate.resolve();
    await cache.ensureStreaming();
  };
  const push = (frame: framer.Frame): void => streams.current.push(frame);
  const change = (...keys: string[]): void =>
    push(
      new framer.Frame({
        [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(
          keys.map((key) => `${secret.TYPE_RESOURCE_ID.type}:${key}`),
        ),
      }),
    );
  const reconnect = async (): Promise<void> => {
    const { epoch } = cache;
    const dropped = streams.current;
    streams.current = new PushStreamer();
    dropped.drop();
    await expect.poll(() => cache.epoch).toBe(epoch + 1);
  };
  const miss = (): void => onMissed?.();
  return {
    secrets,
    core,
    errors,
    usesRequests,
    listFetches,
    createKeys,
    push,
    change,
    reconnect,
    open,
    miss,
    close: async (): Promise<void> => await cache.close(),
  };
};

type Fake = Awaited<ReturnType<typeof createFakeSecrets>>;

describe("Secret", () => {
  describe("create", () => {
    it("should create a stored secret", async () => {
      const name = `Broker password ${id.create()}`;
      const client = createTestClient();
      const s = await client.secrets.create({
        name,
        source: "stored",
        value: "hunter2",
      });
      expect(s).toMatchObject({ name, source: "stored" });
      expect(s.updated.valueOf()).toBeGreaterThan(0n);
    });

    it("should create a file secret", async () => {
      const client = createTestClient();
      const name = `Client key ${id.create()}`;
      const r = await client.racks.create({ name: "File secret" });
      const s = await client.secrets.create({
        name,
        source: "file",
        filename: "client.key",
        rack: r.key,
      });
      expect(s).toMatchObject({
        name,
        source: "file",
        filename: "client.key",
        rack: r.key,
      });
    });

    it("should create multiple secrets", async () => {
      const name = `Token ${id.create()}`;
      const keyFile = `Key file ${id.create()}`;
      const client = createTestClient();
      const r = await client.racks.create({ name: "Multiple secrets" });
      const secrets = await client.secrets.create([
        { name, source: "stored", value: "abc" },
        { name: keyFile, source: "file", filename: "key.pem", rack: r.key },
      ]);
      expect(secrets).toHaveLength(2);
      expect(secrets[0]).toMatchObject({ name, source: "stored" });
      expect(secrets[1]).toMatchObject({ name: keyFile, source: "file" });
    });

    it("should refuse a key that exists", async () => {
      const name = `API key ${id.create()}`;
      const client = createTestClient();
      const first = await client.secrets.create({
        name,
        source: "stored",
        value: "one",
      });
      await expect(
        client.secrets.create({
          key: first.key,
          name: `API key v2 ${id.create()}`,
          source: "stored",
          value: "two",
        }),
      ).rejects.toThrow(ValidationError);
      const retrieved = await createTestClient().secrets.retrieve({ key: first.key });
      expect(retrieved.name).toEqual(name);
    });
  });

  describe("retrieve", () => {
    it("should retrieve a secret by key", async () => {
      const client = createTestClient();
      const created = await client.secrets.create({
        name: `Retrieve ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const retrieved = await createTestClient().secrets.retrieve(created.key);
      expect(retrieved).toEqual(created);
    });

    it("should retrieve multiple secrets", async () => {
      const suffix = id.create();
      const names = [`Multi 1 ${suffix}`, `Multi 2 ${suffix}`];
      const client = createTestClient();
      const created = await client.secrets.create([
        { name: names[0], source: "stored", value: "a" },
        { name: names[1], source: "stored", value: "b" },
      ]);
      const keys = created.map((s) => s.key);
      const retrieved = await createTestClient().secrets.retrieve(keys);
      expect(retrieved.map((s) => s.name).sort()).toEqual(names);
    });

    it("should retrieve the file secrets of a rack", async () => {
      const client = createTestClient();
      const [r, other] = await Promise.all([
        client.racks.create({ name: "Filtered" }),
        client.racks.create({ name: "Other" }),
      ]);
      const [kept] = await client.secrets.create([
        { name: `On rack ${id.create()}`, source: "file", filename: "a", rack: r.key },
        {
          name: `On other rack ${id.create()}`,
          source: "file",
          filename: "b",
          rack: other.key,
        },
        { name: `Stored ${id.create()}`, source: "stored", value: "c" },
      ]);
      expect(await createTestClient().secrets.retrieve({ racks: [r.key] })).toEqual([
        kept,
      ]);
    });

    it("should add a file secret of a watched rack to the watch", async () => {
      const client = createTestClient();
      const [r, other] = await Promise.all([
        client.racks.create({ name: "Watched" }),
        client.racks.create({ name: "Unwatched" }),
      ]);
      const list = client.secrets.watch({ racks: [r.key] });
      const off = list.onChange(() => {});
      try {
        expect((await list.retrieve()).records).toEqual([]);
        const [added] = await client.secrets.create([
          {
            name: `Watched ${id.create()}`,
            source: "file",
            filename: "a",
            rack: r.key,
          },
          {
            name: `Unwatched ${id.create()}`,
            source: "file",
            filename: "b",
            rack: other.key,
          },
        ]);
        await expect.poll(() => expectLive(list.getCached()).records).toEqual([added]);
      } finally {
        off();
      }
    });

    it("should leave out a key that no secret has in a filter", async () => {
      const client = createTestClient();
      const s = await client.secrets.create({
        name: `Kept ${id.create()}`,
        source: "stored",
        value: "a",
      });
      const retrieved = await createTestClient().secrets.retrieve({
        key: [s.key, uuid.create()],
      });
      expect(retrieved.map((r) => r.key)).toEqual([s.key]);
    });

    it("should retrieve empty uses for a secret that nothing uses", async () => {
      const client = createTestClient();
      const s = await client.secrets.create({
        name: `Unused ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const [retrieved] = await client.secrets.retrieve({
        key: [s.key],
        includeUses: true,
      });
      expect(retrieved.uses).toEqual([]);
      expect((await client.secrets.retrieve(s.key)).uses).toBeUndefined();
    });

    it("should retrieve the uses of a secret by key", async () => {
      const client = createTestClient();
      const s = await client.secrets.create({
        name: `Unused by key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const retrieved = await client.secrets.retrieve({
        key: s.key,
        includeUses: true,
      });
      expect(retrieved).toEqual({ ...s, uses: [] });
      expect((await client.secrets.retrieve({ key: s.key })).uses).toBeUndefined();
    });

    it("should read the uses of a secret created after a watched list", async () => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const list = client.secrets.watch({ includeUses: true });
      const off = list.onChange(() => {});
      await list.retrieve();
      try {
        const c = await createTestClient().certificates.create({
          name: `Watched uses ${id.create()}`,
          source: "stored",
          pem: PEM,
          privateKeyPem: PRIVATE_KEY,
        });
        assert(c.source === "stored" && c.privateKey != null);
        const { privateKey } = c;
        await expect
          .poll(() => list.getCached()?.records.find((r) => r.key === privateKey)?.uses)
          .toEqual([{ type: "certificate", key: c.key }]);
      } finally {
        off();
      }
    });

    it("should read fresh uses in a list for a secret created again", async () => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const list = client.secrets.watch({ includeUses: true });
      const off = list.onChange(() => {});
      await list.retrieve();
      const usesOf = (key: secret.Key) =>
        list.getCached()?.records.find((r) => r.key === key)?.uses;
      try {
        const c = await client.certificates.create({
          name: `Recreated key ${id.create()}`,
          source: "stored",
          pem: PEM,
          privateKeyPem: PRIVATE_KEY,
        });
        assert(c.source === "stored" && c.privateKey != null);
        const { privateKey } = c;
        await expect
          .poll(() => usesOf(privateKey))
          .toEqual([{ type: "certificate", key: c.key }]);
        await client.certificates.delete(c.key);
        await expect.poll(() => usesOf(privateKey)).toBeUndefined();
        await client.secrets.create({
          key: privateKey,
          name: `Recreated key ${id.create()}`,
          source: "stored",
          value: "abc",
        });
        await expect.poll(() => usesOf(privateKey)).toEqual([]);
      } finally {
        off();
      }
    });

    it.each([
      { name: "a delete of the secret", releaseFirst: true },
      { name: "a secret is deleted and created again", releaseFirst: false },
    ])("should drop the uses a list reads before $name", async ({ releaseFirst }) => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const c = await client.certificates.create({
        name: `Overtaken key ${id.create()}`,
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      await client.secrets.retrieve(privateKey);
      const { responded, release } = holdResponses(client, "/secret/retrieve");
      const list = client.secrets.watch({ includeUses: true });
      const off = list.onChange(() => {});
      try {
        const fetched = list.retrieve();
        await responded;
        await client.certificates.delete(c.key);
        await expect
          .poll(() =>
            query.Deleted.matches(client.secrets.watch(privateKey).getCached()),
          )
          .toBe(true);
        const resolve = async () => {
          release();
          await fetched;
        };
        if (releaseFirst) await resolve();
        await client.secrets.create({
          key: privateKey,
          name: `Overtaken key ${id.create()}`,
          source: "stored",
          value: "abc",
        });
        if (!releaseFirst) await resolve();
        await expect
          .poll(() => list.getCached()?.records.find((r) => r.key === privateKey)?.uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it(
      "should page a list that reads uses with a cursor",
      { retry: RECONCILE_RETRY },
      async () => {
        const prefix = id.create();
        const writer = createTestClient();
        for (const i of [0, 1])
          await writer.secrets.create({
            name: `${prefix}-${i}`,
            source: "stored",
            value: "abc",
          });
        const client = createTestClient();
        const count = await countRequests(client);
        const list = client.secrets.watch({
          name: { startsWith: prefix },
          includeUses: true,
          limit: 1,
        });
        const off = list.onChange(() => {});
        try {
          await list.retrieve();
          const window = await list.more(1);
          expect(window.records.map(({ uses }) => uses)).toEqual([[], []]);
          // A uses refetch of a page record retrieves by key, with no limit.
          const afters = count
            .to("/secret/retrieve")
            .filter((req) => (req as { limit?: number }).limit != null)
            .map((req) => (req as { after?: unknown }).after);
          expect(afters).toEqual([undefined, expect.anything()]);
        } finally {
          off();
        }
      },
    );

    it(
      "should list a secret that the client creates with no fetch",
      { retry: RECONCILE_RETRY },
      async () => {
        const prefix = id.create();
        const client = createTestClient();
        await waitForStreamLive(client.connection);
        const list = client.secrets.watch({
          name: { startsWith: prefix },
          includeUses: true,
        });
        const off = list.onChange(() => {});
        try {
          await list.retrieve();
          const count = await countRequests(client);
          const created = await client.secrets.create({
            name: `${prefix}-0`,
            source: "stored",
            value: "abc",
          });
          expect(
            list.getCached()?.records.map(({ key, uses }) => ({ key, uses })),
          ).toEqual([{ key: created.key, uses: [] }]);
          // Past the debounce of a refetch that the echo of the set could start.
          await sleep.sleep(TimeSpan.milliseconds(500));
          // A refetch of uses selects by key, and a fetch of the list by name.
          const listFetches = count
            .to("/secret/retrieve")
            .filter((req) => (req as { where: { name?: unknown } }).where.name != null);
          expect(listFetches).toHaveLength(0);
        } finally {
          off();
        }
      },
    );

    it(
      "should fetch a list that reads uses again only for a foreign secret it matches",
      { retry: RECONCILE_RETRY },
      async () => {
        const [prefix, otherName] = [id.create(), id.create()];
        const writer = createTestClient();
        const create = async (name: string) =>
          (await writer.secrets.create({ name, source: "stored", value: "abc" })).key;
        await expectUsesFetchOnlyOnMatch({
          route: "/secret/retrieve",
          watchMatched: (c) =>
            c.secrets.watch({ name: { startsWith: prefix }, includeUses: true }),
          watchForeign: (c) => c.secrets.watch({ name: { eq: otherName } }),
          createMatched: async () => await create(`${prefix}-0`),
          createForeign: async () => await create(otherName),
        });
      },
    );

    it("should refetch the uses of a secret for a new subscriber", async () => {
      const client = createTestClient({ clock });
      await waitForStreamLive(client.connection);
      const c = await client.certificates.create({
        name: `Gap ${id.create()}`,
        source: "stored",
        pem: PEM,
        privateKeyPem: PRIVATE_KEY,
      });
      assert(c.source === "stored" && c.privateKey != null);
      const { privateKey } = c;
      const q = { key: privateKey, includeUses: true };
      const off = client.secrets.watch(q).onChange(() => {});
      const before = await client.secrets.retrieve(q);
      expect(before.uses).toEqual([{ type: "certificate", key: c.key }]);
      vi.useFakeTimers({
        toFake: ["setTimeout", "clearTimeout"],
        shouldAdvanceTime: true,
      });
      try {
        off();
        // Past the teardown grace window, so nothing maintains the answer.
        await vi.advanceTimersByTimeAsync(TimeSpan.seconds(6).milliseconds);
      } finally {
        vi.useRealTimers();
      }
      await client.certificates.delete(c.key);
      await expect
        .poll(() => query.Deleted.matches(client.secrets.watch(privateKey).getCached()))
        .toBe(true);
      await client.secrets.create({
        key: privateKey,
        name: `Gap ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const offAgain = client.secrets.watch(q).onChange(() => {});
      try {
        await expect
          .poll(() => {
            const cached = client.secrets.watch(q).getCached();
            return query.isLive(cached) ? cached.uses : undefined;
          })
          .toEqual([]);
      } finally {
        offAgain();
      }
    });

    it("should update the uses of a secret when a task starts using it", async () => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const s = await client.secrets.create({
        name: `Routing key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const q = { key: s.key, includeUses: true };
      const off = client.secrets.watch(q).onChange(() => {});
      try {
        expect((await client.secrets.retrieve(q)).uses).toEqual([]);
        const r = await client.racks.create({ name: "Uses" });
        const t = await r.createTask({
          name: `Alerts ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: s.key },
        });
        await expect
          .poll(() => expectLive(client.secrets.watch(q).getCached()).uses)
          .toEqual([task.resourceID(t.key)]);
        await client.tasks.delete(t.key);
        await expect
          .poll(() => expectLive(client.secrets.watch(q).getCached()).uses)
          .toEqual([]);
      } finally {
        off();
      }
    });

    it("should refetch uses that change while a list reads them", async () => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const s = await client.secrets.create({
        name: `Listed routing key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const held = holdResponses(client, "/secret/retrieve");
      const list = client.secrets.watch({ includeUses: true });
      const off = list.onChange(() => {});
      const usesOf = () => list.getCached()?.records.find((r) => r.key === s.key)?.uses;
      try {
        const fetched = list.retrieve();
        await held.responded;
        const r = await client.racks.create({ name: "Listed uses" });
        const t = await r.createTask({
          name: `Alerts ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: s.key },
        });
        await waitForEarlierChanges(client);
        held.release();
        await fetched;
        await observe.until(
          list,
          () => list.getCached(),
          () => usesOf()?.length === 1,
        );
        expect(usesOf()).toEqual([task.resourceID(t.key)]);
      } finally {
        off();
      }
    });

    it("should apply refetched uses in the order of the changes", async () => {
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const s = await client.secrets.create({
        name: `Ordered routing key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const r = await client.racks.create({ name: "Ordered uses" });
      const createUser = async () =>
        await r.createTask({
          name: `Alerts ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: s.key },
        });
      const [first, last] = [await createUser(), await createUser()];
      const q = { key: s.key, includeUses: true };
      const watch = client.secrets.watch(q);
      const off = watch.onChange(() => {});
      try {
        expect((await client.secrets.retrieve(q)).uses).toHaveLength(2);
        // A change to any secret during that retrieve starts a refetch, so the held one
        // may predate the delete. It reads a use either way.
        const held = holdResponses(client, "/secret/retrieve");
        await client.tasks.delete(first.key);
        await held.responded;
        await client.tasks.delete(last.key);
        await waitForEarlierChanges(client);
        expect(held.sent()).toBe(1);
        held.release();
        // Only a refetch after the last delete reads no uses.
        await observe.until(
          watch,
          () => watch.getCached(),
          (cached) => query.isLive(cached) && cached.uses?.length === 0,
        );
      } finally {
        off();
      }
    });

    it("should apply other changes while it refetches uses", async () => {
      const renamed = `Renamed routing key ${id.create()}`;
      const client = createTestClient();
      await waitForStreamLive(client.connection);
      const s = await client.secrets.create({
        name: `Waiting routing key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const q = { key: s.key, includeUses: true };
      const offUses = client.secrets.watch(q).onChange(() => {});
      const off = client.secrets.watch(s.key).onChange(() => {});
      try {
        await client.secrets.retrieve(q);
        const held = holdResponses(client, "/secret/retrieve");
        const r = await client.racks.create({ name: "Waiting uses" });
        await r.createTask({
          name: `Alerts ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: s.key },
        });
        await held.responded;
        await createTestClient().secrets.rename(s.key, renamed);
        await expect
          .poll(() => expectLive(client.secrets.watch(s.key).getCached()).name)
          .toBe(renamed);
        held.release();
      } finally {
        off();
        offUses();
      }
    });

    it("should report no error for a uses refetch that a close stops", async () => {
      const internal: Error[] = [];
      const client = createTestClient({
        onInternalError: (error) => internal.push(error),
      });
      await waitForStreamLive(client.connection);
      const s = await client.secrets.create({
        name: `Closed routing key ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const q = { key: s.key, includeUses: true };
      client.secrets.watch(q).onChange(() => {});
      await client.secrets.retrieve(q);
      const held = holdResponses(client, "/secret/retrieve");
      const r = await client.racks.create({ name: "Closed uses" });
      await r.createTask({
        name: `Alerts ${id.create()}`,
        type: "pagerduty_alert",
        config: { routingKey: s.key },
      });
      await held.responded;
      await client.close();
      held.release();
      // Long enough for the refetch to fail.
      await sleep.sleep(TimeSpan.milliseconds(500));
      expect(internal).toEqual([]);
    });

    it("should search for secrets by name", async () => {
      const client = createTestClient();
      const name = `${id.create()} password`;
      const created = await client.secrets.create({
        name,
        source: "stored",
        value: "abc",
      });
      expect(await client.secrets.retrieve({ searchTerm: name })).toContainEqual(
        created,
      );
    });

    it("should retrieve a secret by name", async () => {
      const name = `${id.create()} token`;
      const created = await createTestClient().secrets.create({
        name,
        source: "stored",
        value: "abc",
      });
      expect(await createTestClient().secrets.retrieve(name)).toEqual(created);
    });

    it("should page secrets in name order with a cursor", async () => {
      const prefix = id.create();
      const created = await createTestClient().secrets.create(
        ["C", "A", "B"].map((n) => ({
          name: `${prefix} ${n}`,
          source: "stored" as const,
          value: "v",
        })),
      );
      const keys = created.map((s) => s.key);
      const order = { field: "name" as const };
      const client = createTestClient();
      const first = await client.secrets.retrieve({ key: keys, order, limit: 2 });
      expect(first.map((s) => s.name)).toEqual([`${prefix} A`, `${prefix} B`]);
      const last = first[1];
      const second = await client.secrets.retrieve({
        key: keys,
        order,
        after: { key: last.key, name: last.name },
      });
      expect(second.map((s) => s.name)).toEqual([`${prefix} C`]);
    });

    it("should add a new secret to a watched list", async () => {
      const prefix = id.create();
      const client = createTestClient();
      const list = client.secrets.watch({ searchTerm: prefix });
      await list.retrieve();
      const seen: string[][] = [];
      const stop = list.onChange((w) => {
        if (w != null) seen.push(w.records.map((s) => s.name));
      });
      try {
        await waitForStreamLive(client.connection);
        await createTestClient().secrets.create({
          name: `${prefix} watched`,
          source: "stored",
          value: "v",
        });
        await expect.poll(() => seen.at(-1)).toContain(`${prefix} watched`);
      } finally {
        stop();
      }
    });

    it("should throw a NotFoundError for a missing key", async () => {
      const key = uuid.create();
      const res = createTestClient().secrets.retrieve(key);
      await expect(res).rejects.toThrow(NotFoundError);
      await expect(res).rejects.toThrow(`secret with key ${key} not found`);
    });
  });

  describe("replaceValue", () => {
    it("should move updated forward and keep the name", async () => {
      const name = `Token ${id.create()}`;
      const client = createTestClient();
      const s = await client.secrets.create({
        name,
        source: "stored",
        value: "a",
      });
      await client.secrets.replaceValue(s.key, "b");
      const got = await createTestClient().secrets.retrieve({ key: s.key });
      expect(got.name).toBe(name);
      expect(got.updated.after(s.updated)).toBe(true);
    });

    it("should refuse an empty value", async () => {
      const name = `Token ${id.create()}`;
      const client = createTestClient();
      const s = await client.secrets.create({
        name,
        source: "stored",
        value: "a",
      });
      await expect(client.secrets.replaceValue(s.key, "")).rejects.toThrow(PathError);
    });
  });

  describe("rename", () => {
    it("should rename a secret", async () => {
      const renamed = `After ${id.create()}`;
      const client = createTestClient();
      const s = await client.secrets.create({
        name: `Before ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      await client.secrets.rename(s.key, renamed);
      const retrieved = await createTestClient().secrets.retrieve({ key: s.key });
      expect(retrieved).toMatchObject({ name: renamed, source: "stored" });
    });

    it("should update the cache of another client", async () => {
      const before = `Remote ${id.create()}`;
      const client = createTestClient();
      const remote = createTestClient();
      const s = await client.secrets.create({
        name: before,
        source: "stored",
        value: "abc",
      });
      expect((await client.secrets.retrieve({ key: s.key })).name).toBe(before);
      const name = `renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await remote.secrets.rename(s.key, name);
      await expect
        .poll(async () => (await client.secrets.retrieve({ key: s.key })).name)
        .toBe(name);
    });

    it("should reject an empty name", async () => {
      const name = `Keep ${id.create()}`;
      const client = createTestClient();
      const s = await client.secrets.create({
        name,
        source: "stored",
        value: "abc",
      });
      const rename = client.secrets.rename(s.key, "");
      await expect(rename).rejects.toThrow(PathError);
      await expect(rename).rejects.toThrow("name: required");
      expect((await client.secrets.retrieve({ key: s.key })).name).toBe(name);
    });
  });

  describe("dispatch", () => {
    it("should refuse a set of the value before it sends", async () => {
      const client = createTestClient();
      const s = await client.secrets.create({
        name: `Hidden ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const send = spyOnSend(client);
      await expect(
        client.secrets.dispatch(s.key, secret.set({ path: ["value"], value: "x" })),
      ).rejects.toThrow('no editable field at "value"');
      expect(requestsTo(send, "/secret/dispatch")).toEqual([]);
    });
  });

  describe("delete", () => {
    it("should delete secrets", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Delete" });
      const secrets = await client.secrets.create([
        { name: `Delete 1 ${id.create()}`, source: "stored", value: "a" },
        { name: `Delete 2 ${id.create()}`, source: "file", filename: "b", rack: r.key },
      ]);
      const keys = secrets.map((s) => s.key);
      await client.secrets.delete(keys);
      const res = createTestClient().secrets.retrieve(keys[0]);
      await expect(res).rejects.toThrow(NotFoundError);
      await expect(res).rejects.toThrow(`secret with key ${keys[0]} not found`);
    });

    describe("of a secret read with its uses", () => {
      /** Creates a secret and a client whose internal errors it records. */
      const createReader = async () => {
        const internal: Error[] = [];
        const client = createTestClient({ onInternalError: (e) => internal.push(e) });
        const s = await client.secrets.create({
          name: `Deleted with uses ${id.create()}`,
          source: "stored",
          value: "abc",
        });
        const q = { key: s.key, includeUses: true };
        const results: Array<query.Cached<secret.Secret> | undefined> = [];
        const watch = () =>
          onTestFinished(client.secrets.watch(q).onChange((r) => results.push(r)));
        return { client, internal, q, results, watch };
      };

      it("should reach a watcher before the Core answers the read", async () => {
        const { client, internal, q, results, watch } = await createReader();
        // The Core gets the read after the delete, so it never answers with the secret.
        const hold = holdRequests(client, "/secret/retrieve");
        watch();
        // The read joins the fetch of the subscription, so that fetch has settled once
        // the read rejects.
        const read = expect(client.secrets.retrieve(q)).rejects.toThrow(NotFoundError);
        await client.secrets.delete(q.key);
        hold.release();
        await read;
        expect(expectDeleted(results.at(-1)).corpse.key).toEqual(q.key);
        expect(internal).toEqual([]);
      });

      it("should reach a watcher after the Core answers the read", async () => {
        const { client, internal, q, results, watch } = await createReader();
        watch();
        await client.secrets.retrieve(q);
        expect(expectLive(results.at(-1)).uses).toEqual([]);
        await client.secrets.delete(q.key);
        expect(expectDeleted(results.at(-1)).corpse.key).toEqual(q.key);
        expect(internal).toEqual([]);
      });
    });
  });

  describe("grant", () => {
    const createScanTask = async (
      client: ReturnType<typeof createTestClient>,
      rackKey: rack.Key,
    ): Promise<task.Key> =>
      (
        await client.tasks.create({
          name: `Grant scanner ${id.create()}`,
          type: "sift_scan",
          rack: rackKey,
          config: { rate: 1 },
        })
      ).key;

    it("should return the key of a new grant", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const s = await client.secrets.create({
        name: `Grant ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const params: secret.GrantParams = {
        subject: rack.resourceID(r.key),
        secrets: [s.key],
        command: {
          task: await createScanTask(client, r.key),
          type: "test_connection",
          args: { connection: { uri: "sift.example.com" } },
        },
      };
      const first = await client.secrets.grant(params);
      const second = await client.secrets.grant(params);
      expect(first).toHaveLength(36);
      expect(second).not.toEqual(first);
    });

    it("should send command args in snake case, as a task reads them", async () => {
      const { secrets, core } = await createFakeSecrets({ streamless: true });
      await secrets.grant({
        subject: rack.resourceID(1),
        secrets: [uuid.create()],
        command: {
          task: uuid.create(),
          type: "test_connection",
          args: { connection: { apiKey: "k", recordKey: "r" } },
        },
      });
      expect(core.grantArgs).toEqual([
        { connection: { api_key: "k", record_key: "r" } },
      ]);
    });

    it("should run the command that a grant holds with its secrets", async () => {
      const client = createTestClient();
      const r = await client.racks.retrieveEmbedded("kafka");
      const scan = await client.tasks.retrieve({
        type: "kafka_scan",
        rack: r.key,
        one: true,
      });
      const s = await client.secrets.create({
        name: `Kafka password ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const grant = await client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [s.key],
        command: {
          task: scan.key,
          type: "test_connection",
          args: {
            cluster: {
              key: uuid.create(),
              name: "Unreachable",
              rack: r.key,
              brokers: [{ host: "127.0.0.1", port: 1 }],
              auth: { mechanism: "plain", username: "user", password: s.key },
            },
          },
        },
      });
      const state = await scan.executeCommandSync({
        type: "test_connection",
        timeout: TimeSpan.seconds(10),
        args: { grant },
      });
      expect(state.message).toBe("Failed to reach broker");
    });

    it("should throw a NotFoundError for a missing secret", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const key = uuid.create();
      const grant = client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [key],
        command: { task: await createScanTask(client, r.key), type: "test_connection" },
      });
      await expect(grant).rejects.toThrow(NotFoundError);
      await expect(grant).rejects.toThrow(`Secrets with keys [${key}] not found`);
    });

    it("should throw a PathError for a task on another rack", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const other = await client.racks.create({ name: "Other rack" });
      const s = await client.secrets.create({
        name: `Grant ${id.create()}`,
        source: "stored",
        value: "abc",
      });
      const grant = client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [s.key],
        command: {
          task: await createScanTask(client, other.key),
          type: "test_connection",
        },
      });
      await expect(grant).rejects.toThrow(PathError);
      await expect(grant).rejects.toThrow(`is not on rack:${r.key}`);
    });

    it("should grant a file certificate of the subject rack", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const c = await client.certificates.create({
        name: `Grant certificate ${id.create()}`,
        source: "file",
        path: "/etc/synnax/client.crt",
        rack: r.key,
      });
      const grant = await client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [],
        certificates: [c.key],
        command: { task: await createScanTask(client, r.key), type: "test_connection" },
      });
      expect(grant).toHaveLength(36);
    });

    it("should throw a ValidationError for a file certificate of another rack", async () => {
      const client = createTestClient();
      const r = await client.racks.create({ name: "Grant rack" });
      const other = await client.racks.create({ name: "Other rack" });
      const c = await client.certificates.create({
        name: `Other certificate ${id.create()}`,
        source: "file",
        path: "/etc/synnax/client.crt",
        rack: other.key,
      });
      const grant = client.secrets.grant({
        subject: rack.resourceID(r.key),
        secrets: [],
        certificates: [c.key],
        command: { task: await createScanTask(client, r.key), type: "test_connection" },
      });
      await expect(grant).rejects.toThrow(ValidationError);
      await expect(grant).rejects.toThrow(
        `certificate "${c.name}" is a file of rack ${other.key}, not of rack:${r.key}`,
      );
    });
  });

  describe("record cap", () => {
    it("should keep the uses of a held secret when it trims uses", async () => {
      const { secrets, push } = await createFakeSecrets({ recordCap: 4 });
      const [held, ...others] = Array.from({ length: 6 }, () => uuid.create());
      const q = { key: held, includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
      // The fifth read trims once. The sixth trims again and drops the oldest uses.
      // Each trim runs on the next task.
      for (const key of others) {
        await secrets.retrieve({ key, includeUses: true });
        await scheduler.nextTask();
      }
      push(
        new framer.Frame({
          [secret.ACTION_CHANNEL_NAME]: new Series([
            {
              key: held,
              dispatchKey: "remote-dispatch",
              seq: 1,
              actions: [
                secret.create({
                  secret: { key: held, name: "Renamed", source: "stored", updated: 0 },
                }),
              ],
            },
          ]),
        }),
      );
      await expect
        .poll(() => expectLive(secrets.watch(q).getCached()).name)
        .toBe("Renamed");
      expect(expectLive(secrets.watch(q).getCached()).uses).toEqual(usesOf(held));
    });
  });

  describe("uses refetch", () => {
    const PAST_DEBOUNCE = TimeSpan.seconds(1).milliseconds;
    const PAST_GRACE = TimeSpan.seconds(6).milliseconds;
    // A failed refetch is reported after its three retries, 1 s, 2 s, and 4 s apart.
    const PAST_RETRIES = TimeSpan.seconds(1 + 2 + 4).milliseconds;

    const useFakeTimers = (): void => {
      vi.useFakeTimers({
        toFake: ["setTimeout", "clearTimeout"],
        shouldAdvanceTime: true,
      });
      onTestFinished(() => {
        vi.useRealTimers();
      });
    };

    it("should not retrieve uses after the last query that asks for them stops", async () => {
      useFakeTimers();
      const { secrets, usesRequests, change } = await createFakeSecrets();
      const stopped = { key: uuid.create(), includeUses: true };
      const off = secrets.watch(stopped).onChange(() => {});
      await secrets.retrieve(stopped);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      change(stopped.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[stopped.key]]);
      const watched = { key: uuid.create(), includeUses: true };
      onTestFinished(secrets.watch(watched).onChange(() => {}));
      await secrets.retrieve(watched);
      change(stopped.key, watched.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[stopped.key], [watched.key], [watched.key]]);
    });

    it("should keep the no uses of a secret that a refetch meets during its create", async () => {
      useFakeTimers();
      const { secrets, core, listFetches, change, createKeys } =
        await createFakeSecrets();
      core.usesOf = () => [];
      const prefix = id.create();
      const list = secrets.watch({ name: { startsWith: prefix }, includeUses: true });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      const create = Promise.withResolvers<void>();
      core.create = create.promise;
      const created = secrets.create({
        name: `${prefix}-0`,
        source: "stored",
        value: "a",
      });
      await expect.poll(() => createKeys.length).toBe(1);
      change(createKeys[0]);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      create.resolve();
      const { key } = await created;
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(list.getCached()?.records.map(({ key, uses }) => ({ key, uses }))).toEqual(
        [{ key, uses: [] }],
      );
      expect(listFetches.count).toBe(1);
    });

    it("should retrieve uses once for a burst of changes", async () => {
      useFakeTimers();
      const { secrets, usesRequests, change } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
      for (let i = 0; i < 10; i++) change(q.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[q.key], [q.key]]);
    });

    it("should refetch only the uses that a query watches", async () => {
      useFakeTimers();
      const { secrets, usesRequests, change } = await createFakeSecrets();
      const [watched, unwatched] = [uuid.create(), uuid.create()];
      await secrets.retrieve({ key: unwatched, includeUses: true });
      onTestFinished(secrets.watch({ key: unwatched }).onChange(() => {}));
      const q = { key: watched, includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
      change(watched, unwatched);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[unwatched], [watched], [watched]]);
    });

    it("should refetch only the watched uses that a change names", async () => {
      useFakeTimers();
      const { secrets, usesRequests, change } = await createFakeSecrets();
      const [named, other] = [uuid.create(), uuid.create()];
      for (const key of [named, other]) {
        const q = { key, includeUses: true };
        onTestFinished(secrets.watch(q).onChange(() => {}));
        await secrets.retrieve(q);
      }
      change(named);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[named], [other], [named]]);
    });

    it("should retrieve no uses for a change to a record of another type", async () => {
      useFakeTimers();
      const { secrets, usesRequests, push } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
      push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([`channel:${q.key}`]),
        }),
      );
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[q.key]]);
    });

    /**
     * Creates fake secrets with a query whose answer the client holds without its uses,
     * so that only a refetch can answer a new subscriber.
     */
    const createLackingUses = async () => {
      const fake = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = fake.secrets.watch(q).onChange(() => {});
      await fake.secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      // Nothing watches the uses now, so the refetch that the change starts drops them.
      fake.change(q.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      return { ...fake, q };
    };

    /**
     * Creates fake secrets as {@link createLackingUses} does, but drops the uses with a
     * delete and a set of the secret, so the stream can be down or absent.
     */
    const createRecreated = async (options: {
      closed?: boolean;
      streamless?: boolean;
    }) => {
      const fake = await createFakeSecrets(options);
      const q = { key: uuid.create(), includeUses: true };
      const off = fake.secrets.watch(q).onChange(() => {});
      await fake.secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      await fake.secrets.delete(q.key);
      await fake.secrets.create({
        key: q.key,
        name: q.key,
        source: "stored",
        value: "a",
      });
      return { ...fake, q };
    };

    const reported = (cause: Error) =>
      expect.objectContaining({
        message: "Failed to keep a view current",
        subject: "Secrets",
        cause,
      });

    it("should report a failed refetch of uses that a new subscriber lacks", async () => {
      useFakeTimers();
      const { secrets, core, errors, q } = await createLackingUses();
      core.failure = new Error("failed to retrieve uses");
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(secrets.watch(q).getCached()).toBeUndefined();
      expect(errors).toEqual([]);
      await vi.advanceTimersByTimeAsync(PAST_RETRIES);
      expect(errors.splice(0)).toEqual([reported(core.failure)]);
    });

    it("should report a refetch of uses that times out while the stream is live", async () => {
      useFakeTimers();
      const { secrets, core, errors, q } = await createLackingUses();
      core.failure = new Timeout("retrieve timed out");
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(errors.splice(0)).toEqual([reported(core.failure)]);
    });

    it("should report a failed refetch of uses for a client with no stream", async () => {
      useFakeTimers();
      const { secrets, core, errors, q } = await createRecreated({ streamless: true });
      core.failure = new Error("failed to retrieve uses");
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(errors).toEqual([]);
      await vi.advanceTimersByTimeAsync(PAST_RETRIES);
      expect(errors.splice(0)).toEqual([reported(core.failure)]);
    });

    it("should refetch uses after a reconnect instead of reporting a failure while the stream is down", async () => {
      useFakeTimers();
      const { secrets, core, q, open } = await createRecreated({ closed: true });
      core.failure = new Error("failed to retrieve uses");
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(secrets.watch(q).getCached()).toBeUndefined();
      core.failure = undefined;
      await open();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(expectLive(secrets.watch(q).getCached()).uses).toEqual(usesOf(q.key));
    });

    it("should not report a failed refetch of uses after the last subscriber leaves", async () => {
      useFakeTimers();
      const { secrets, core, q } = await createLackingUses();
      core.holding = true;
      const off = secrets.watch(q).onChange(() => {});
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(core.held).toHaveLength(1);
      off();
      core.failure = new Error("failed to retrieve uses");
      core.held.splice(0).forEach((release) => release());
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    });

    it("should keep the uses of a query that watches again inside the grace", async () => {
      useFakeTimers();
      const { secrets, usesRequests, change } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = secrets.watch(q).onChange(() => {});
      await secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(2).milliseconds);
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      expect(expectLive(secrets.watch(q).getCached()).uses).toEqual(usesOf(q.key));
      expect(usesRequests).toEqual([[q.key]]);
      change(q.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[q.key], [q.key]]);
    });

    it("should keep the uses of a list closed past the grace", async () => {
      useFakeTimers();
      const { secrets } = await createFakeSecrets();
      const key = uuid.create();
      const list = secrets.watch({ where: { key: { in: [key] } }, includeUses: true });
      const off = list.onChange(() => {});
      await list.retrieve();
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      expect(list.getCached()?.records.map((s) => s.uses)).toEqual([usesOf(key)]);
    });

    it("should fetch the uses of a closed list that a change dropped", async () => {
      useFakeTimers();
      const { secrets, change } = await createFakeSecrets();
      const key = uuid.create();
      const list = secrets.watch({ where: { key: { in: [key] } }, includeUses: true });
      const off = list.onChange(() => {});
      await list.retrieve();
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      change(key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(list.getCached()).toBeUndefined();
      onTestFinished(list.onChange(() => {}));
      expect((await list.retrieve()).records.map((s) => s.uses)).toEqual([usesOf(key)]);
    });

    /**
     * Creates fake secrets with a closed list whose uses a change dropped, so that only
     * a refetch can answer a new subscriber.
     */
    const createListLackingUses = async () => {
      const fake = await createFakeSecrets();
      const key = uuid.create();
      const list = fake.secrets.watch({
        where: { key: { in: [key] } },
        includeUses: true,
      });
      const off = list.onChange(() => {});
      await list.retrieve();
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      fake.change(key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      return { ...fake, list };
    };

    it("should report a failed refetch of a list that lacks its uses", async () => {
      useFakeTimers();
      const { core, errors, list } = await createListLackingUses();
      core.failure = new Error("failed to retrieve uses");
      onTestFinished(list.onChange(() => {}));
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(list.getCached()).toBeUndefined();
      expect(errors).toEqual([]);
      await vi.advanceTimersByTimeAsync(PAST_RETRIES);
      expect(errors.splice(0)).toEqual([
        expect.objectContaining({
          message: "Failed to keep a view current",
          subject: "Secrets",
          cause: core.failure,
        }),
      ]);
    });

    it("should not report a failed refetch of a list after its cache closes", async () => {
      useFakeTimers();
      const { core, list, close } = await createListLackingUses();
      core.holding = true;
      list.onChange(() => {});
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(core.held).toHaveLength(1);
      await close();
      core.failure = new Error("failed to retrieve uses");
      core.held.splice(0).forEach((release) => release());
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    });

    it.each([
      ["a change", async ({ change }: Fake, key: secret.Key) => change(key)],
      ["a reconnect", async ({ reconnect }: Fake) => await reconnect()],
    ])("should not serve a closed query whose uses %s dropped", async (_, drop) => {
      useFakeTimers();
      const fake = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = fake.secrets.watch(q).onChange(() => {});
      await fake.secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      await drop(fake, q.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(fake.secrets.watch(q).getCached()).toBeUndefined();
    });

    it("should not serve a closed query whose uses the first open dropped", async () => {
      useFakeTimers();
      const fake = await createFakeSecrets({ closed: true });
      const q = { key: uuid.create(), includeUses: true };
      const off = fake.secrets.watch(q).onChange(() => {});
      await fake.secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      await fake.open();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(fake.secrets.watch(q).getCached()).toBeUndefined();
    });

    it("should not serve uses that a refetch read before a reconnect", async () => {
      useFakeTimers();
      const { secrets, core, change, reconnect } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = secrets.watch(q).onChange(() => {});
      await secrets.retrieve(q);
      core.holding = true;
      change(q.key);
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      core.usesOf = movedUsesOf;
      await reconnect();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      core.holding = false;
      // The refetch that started before the reconnect replies first.
      for (const release of core.held.splice(0)) {
        release();
        await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      }
      const cached = secrets.watch(q).getCached();
      const uses = cached == null ? undefined : expectLive(cached).uses;
      expect(uses ?? movedUsesOf(q.key)).toEqual(movedUsesOf(q.key));
    });

    it("should not retrieve uses on a reconnect with no query that watches them", async () => {
      useFakeTimers();
      const { secrets, usesRequests, reconnect } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = secrets.watch(q).onChange(() => {});
      await secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      await reconnect();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(usesRequests).toEqual([[q.key]]);
    });

    it("should refetch the uses that a maintained query watches on a miss", async () => {
      useFakeTimers();
      const { secrets, core, miss } = await createFakeSecrets();
      const key = uuid.create();
      const q = { key, includeUses: true };
      onTestFinished(secrets.watch(q).onChange(() => {}));
      await secrets.retrieve(q);
      core.usesOf = movedUsesOf;
      miss();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(expectLive(secrets.watch(q).getCached()).uses).toEqual(movedUsesOf(key));
    });

    it("should not put back uses that a reply read before a refetch dropped them", async () => {
      useFakeTimers();
      const { secrets, core, reconnect } = await createFakeSecrets();
      const q = { key: uuid.create(), includeUses: true };
      const off = secrets.watch(q).onChange(() => {});
      await secrets.retrieve(q);
      off();
      await vi.advanceTimersByTimeAsync(PAST_GRACE);
      core.holding = true;
      await reconnect();
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      core.holding = false;
      core.held.splice(0).forEach((release) => release());
      await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
      expect(secrets.watch(q).getCached()).toBeUndefined();
    });
  });
});
