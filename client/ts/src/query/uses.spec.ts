// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { scheduler, Series } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { framer } from "@/framer";
import {
  AccessDeniedError,
  ExpiredTokenError,
  InternalError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  SessionEndedError,
} from "@/index";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

interface Rec {
  key: string;
  uses?: unknown[];
}

type Request = { keys: string[]; includeUses?: boolean };

// Builds Uses over the recs table of the cache. The params replace the defaults.
const createUses = (
  cache: query.Cache,
  params: Pick<query.UsesConfig<string, Rec, Request>, "retrieve"> &
    Partial<query.UsesConfig<string, Rec, Request>>,
): query.Uses<string, Rec, Request> =>
  new query.Uses<string, Rec, Request>({
    name: "recs",
    cache,
    table: params.table ?? cache.createTable<string, Rec>({ name: "recs" }),
    key: z.string(),
    request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
    type: "recs",
    ...params,
  });

describe("Uses", () => {
  it("should give fetched uses the fetch origin", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const createTable = vi.spyOn(cache, "createTable");
    const uses = createUses(cache, {
      retrieve: async () => [{ key: "a", uses: [] }],
    });
    const i = createTable.mock.calls.findLastIndex(([p]) => p.name === "recs");
    expect(i).toBeGreaterThanOrEqual(0);
    const store = mustAt(createTable.mock.results, i).value;
    const listener = vi.fn();
    store.subscribe(listener);
    await uses.fetch({ keys: ["a"], includeUses: true });
    expect(listener).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ variant: "set", key: "a", origin: "fetch" }),
    );
    await cache.close();
  });

  it("should return the records that strip returns and hold their uses", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const stripped: Rec = { key: "a" };
    const uses = createUses(cache, {
      retrieve: async () => [{ key: "a", uses: ["b"] }],
      strip: () => stripped,
    });
    const {
      records: [record],
    } = await uses.fetch({ keys: ["a"], includeUses: true });
    expect(record).toBe(stripped);
    expect(uses.usesOf("a")).toEqual(["b"]);
    expect(uses.usesOf("b")).toBeUndefined();
    await cache.close();
  });

  it("should hold the seq that a single fetch with uses answers", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const table = cache.createTable<string, Rec>({ name: "recs" });
    const uses = createUses(cache, {
      table,
      retrieve: async () => ({ records: [{ key: "a", uses: [] }], seq: 7 }),
    });
    await uses.single.space.retrieve({ key: "a", includeUses: true });
    expect(table.seqOf("a")).toBe(7);
    await cache.close();
  });

  it.each([
    ["with uses", true],
    ["without uses", false],
  ])("should answer the seq of the read for a fetch %s", async (_, includeUses) => {
    const cache = new query.Cache({ openStreamer: null });
    const uses = createUses(cache, {
      retrieve: async () => ({ records: [{ key: "a", uses: [] }], seq: 7 }),
    });
    const { seq } = await uses.fetch({ keys: ["a"], includeUses });
    expect(seq).toBe(7);
    await cache.close();
  });

  it("should hold no uses for a record that the table already holds", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const table = cache.createTable<string, Rec>({ name: "recs" });
    const uses = createUses(cache, {
      table,
      retrieve: async () => [],
    });
    table.set([{ key: "a" }]);
    uses.created(["a", "b"]);
    const q = { keys: ["a", "b"], includeUses: true };
    expect(uses.match({ key: "a" }, q, true)).toBeNull();
    expect(uses.match({ key: "b" }, q, true)).toBe(true);
    await cache.close();
  });

  it.each([
    ["a record that fails the filter", { includeUses: true }, false, false],
    ["a record whose uses a query does not ask for", {}, true, true],
    ["a record whose uses the client does not hold", { includeUses: true }, true, null],
  ])("should answer the match of %s", async (_, q, matched, expected) => {
    const cache = new query.Cache({ openStreamer: null });
    const uses = createUses(cache, {
      retrieve: async () => [],
    });
    expect(uses.match({ key: "a" }, { keys: ["a"], ...q }, matched)).toBe(expected);
    await cache.close();
  });

  it.each([
    ["cannot reach the Core", () => new Unreachable()],
    ["runs after a logout", () => new MissingCredentialsError()],
    ["runs with an invalid token", () => new InvalidTokenError()],
    ["runs with an expired token", () => new ExpiredTokenError()],
    ["runs after its session ended", () => new SessionEndedError()],
    ["runs with rejected credentials", () => new InvalidCredentialsError()],
  ])("should not report a refetch that %s", async (_, offline) => {
    const onError = vi.fn();
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream, onError });
    const retrieve = vi
      .fn<(request: Request) => Promise<Rec[]>>()
      .mockRejectedValueOnce(offline())
      .mockRejectedValueOnce(new Error("boom"));
    const uses = createUses(cache, {
      retrieve,
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await expect.poll(() => retrieve.mock.calls.length).toBe(1);
    // The second refetch fails in a way that reports, so the first has settled.
    stream.push(
      new framer.Frame({
        [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(["recs:a"]),
      }),
    );
    await expect.poll(() => onError.mock.calls.length).toBe(1);
    const [err] = mustAt(onError.mock.calls, 0);
    expect(InternalError.matches(err)).toBe(true);
    expect(err).toEqual(
      expect.objectContaining({
        message: "Failed to refresh cached data",
        cause: expect.objectContaining({
          message: "failed to refetch recs uses",
          cause: expect.objectContaining({ message: "boom" }),
        }),
      }),
    );
    await cache.close();
  });

  it("should refetch the other uses and drop the uses of a record the caller cannot retrieve", async () => {
    const onError = vi.fn();
    const cache = new query.Cache({
      openStreamer: async () => new PushStreamer(),
      onError,
    });
    const createTable = vi.spyOn(cache, "createTable");
    const retrieve = vi.fn(async ({ keys }: Request): Promise<Rec[]> => {
      if (keys.includes("b")) throw new AccessDeniedError("denied");
      return keys.map((key) => ({ key, uses: [key] }));
    });
    const uses = createUses(cache, {
      retrieve,
    });
    const i = createTable.mock.calls.findLastIndex(([p]) => p.name === "recs");
    expect(i).toBeGreaterThanOrEqual(0);
    const store = mustAt(createTable.mock.results, i).value;
    uses.created(["a", "b"]);
    uses.trigger.attach(
      { keys: ["a", "b"], includeUses: true },
      () => {},
      () => ["a", "b"],
    );
    await cache.ensureStreaming();
    await expect.poll(() => store.get("a")).toEqual({ key: "a", uses: ["a"] });
    expect(store.status("b")).toBe("unknown");
    expect(onError).not.toHaveBeenCalled();
    await cache.close();
  });

  it("should refetch the uses of a watched record during a stream of changes", async () => {
    // The refetch throttle runs on fake time, so the spec sets each gap.
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream });
    let usesOfA: string[] = [];
    const retrieve = vi.fn(async ({ keys }: Request): Promise<Rec[]> =>
      keys.map((key) => ({ key, uses: key === "a" ? usesOfA : [] })),
    );
    const uses = createUses(cache, {
      retrieve,
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(100);
    expect(retrieve).toHaveBeenCalledTimes(1);
    const change = async (key: string): Promise<void> => {
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([`recs:${key}`]),
        }),
      );
      await vi.advanceTimersByTimeAsync(20);
    };
    usesOfA = ["x"];
    await change("a");
    for (let i = 0; i < 20; i++) await change("b");
    expect(uses.usesOf("a")).toEqual(["x"]);
    usesOfA = ["x", "y"];
    await change("a");
    await vi.advanceTimersByTimeAsync(100);
    expect(uses.usesOf("a")).toEqual(["x", "y"]);
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });

  it("should refetch only the watched records whose uses the caller picks", async () => {
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const cache = new query.Cache({ openStreamer: async () => new PushStreamer() });
    const stored: Record<string, string[]> = { a: ["x"], b: ["y"], c: ["x"] };
    const retrieve = vi.fn(async ({ keys }: Request): Promise<Rec[]> =>
      keys.map((key) => ({ key, uses: stored[key] })),
    );
    const uses = createUses(cache, { retrieve });
    await uses.fetch({ keys: ["a", "b", "c"], includeUses: true });
    uses.trigger.attach(
      { keys: ["a", "b"], includeUses: true },
      () => {},
      () => ["a", "b"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(200);
    retrieve.mockClear();
    uses.refresh((held) => held.includes("z"));
    await vi.advanceTimersByTimeAsync(200);
    expect(retrieve).not.toHaveBeenCalled();
    stored.a = ["x2"];
    uses.refresh((held) => held.includes("x"));
    await vi.advanceTimersByTimeAsync(200);
    expect(retrieve.mock.calls.map(([{ keys }]) => keys)).toEqual([["a"]]);
    expect(uses.usesOf("a")).toEqual(["x2"]);
    // Nothing watches c, so it holds no uses that could be stale.
    expect(uses.usesOf("c")).toBeUndefined();
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });

  it("should refetch the uses whose first fetch was in flight at a refresh", async () => {
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const cache = new query.Cache({ openStreamer: async () => new PushStreamer() });
    const first = Promise.withResolvers<Rec[]>();
    const retrieve = vi
      .fn<(request: Request) => Promise<Rec[]>>()
      .mockReturnValueOnce(first.promise)
      .mockResolvedValue([{ key: "a", uses: ["new"] }]);
    const uses = createUses(cache, { retrieve });
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(200);
    const fetched = uses.fetch({ keys: ["a"], includeUses: true });
    uses.refresh(() => true);
    first.resolve([{ key: "a", uses: ["old"] }]);
    await fetched;
    await vi.advanceTimersByTimeAsync(200);
    expect(uses.usesOf("a")).toEqual(["new"]);
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });

  it("should keep the uses of the last change when an earlier refetch replies late", async () => {
    // The refetch throttle runs on fake time, so the spec sets each gap.
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream });
    let usesOfA: string[] = [];
    let calls = 0;
    const { promise: held, resolve: release } = Promise.withResolvers<void>();
    const uses = createUses(cache, {
      retrieve: async ({ keys }: Request): Promise<Rec[]> => {
        calls++;
        const read = usesOfA;
        // The first refetch after a change replies only once the spec releases it.
        if (calls === 2) await held;
        return keys.map((key) => ({ key, uses: key === "a" ? read : [] }));
      },
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(100);
    const change = async (wait: number): Promise<void> => {
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(["recs:a"]),
        }),
      );
      await vi.advanceTimersByTimeAsync(wait);
    };
    usesOfA = ["x"];
    await change(150);
    usesOfA = ["x", "y"];
    await change(300);
    release();
    await vi.advanceTimersByTimeAsync(300);
    expect(calls).toBe(3);
    expect(uses.usesOf("a")).toEqual(["x", "y"]);
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });

  describe("record cap", () => {
    type ListRequest = { prefix: string; includeUses: boolean };

    // Lists records by the prefix of their keys, over a cache that holds 10 records.
    // Each reply waits for reply.
    const createLists = async (
      stored: Rec[],
      reply: (prefix: string) => Promise<void> = async () => {},
    ) => {
      const cache = new query.Cache({
        openStreamer: async () => new PushStreamer(),
        recordCap: 10,
      });
      onTestFinished(async () => await cache.close());
      const table = cache.createTable<string, Rec>({ name: "recs" });
      const uses = new query.Uses<string, Rec, ListRequest>({
        name: "recs",
        cache,
        table,
        key: z.string(),
        request: () => ({ prefix: "", includeUses: true }),
        type: "recs",
        retrieve: async ({ prefix }) => {
          await reply(prefix);
          return stored.filter(({ key }) => key.startsWith(prefix));
        },
      });
      const lists = cache.lists<ListRequest, Rec, string, Rec, string, never>({
        name: "recs",
        table,
        fetch: async (q) => await uses.fetch(q),
        compose: (record, q) => uses.compose(record, q),
        matches: ({ key }, { prefix }) => key.startsWith(prefix),
        cursor: ({ key }) => key,
        compare: (a, b) => a.localeCompare(b),
        triggers: [uses.trigger],
      });
      const other = cache.createTable<string, Rec>({ name: "others" });
      await cache.ensureStreaming();
      return {
        table,
        other,
        uses,
        list: (prefix: string) => lists.list({ prefix, includeUses: true }),
      };
    };

    const recs = (prefix: string, n: number): Rec[] =>
      Array.from({ length: n }, (_, i) => ({
        key: `${prefix}${i.toString().padStart(2, "0")}`,
        uses: [prefix],
      }));

    it("should keep the uses that a reply repeats until its list holds them", async () => {
      const stored = [...recs("a", 2), ...recs("b", 12)];
      const { table, uses, list } = await createLists(stored);
      await uses.fetch({ prefix: "a", includeUses: true });
      await uses.fetch({ prefix: "b", includeUses: true });
      // Each trim runs on the next task.
      await scheduler.nextTask();
      const added: Rec = { key: "ab", uses: [] };
      stored.push(added);
      const watched = list("a");
      const onChange = vi.fn();
      watched.onChange(onChange);
      await watched.retrieve();
      const expected = stored.filter(({ key }) => key.startsWith("a"));
      expect(watched.getCached()?.records).toEqual(expected);
      table.delete(added.key);
      await expect
        .poll(() => onChange.mock.lastCall?.[0]?.records)
        .toEqual(recs("a", 2));
    });

    it.each([
      ["a watched list", true],
      ["an unwatched list", false],
    ])("should return the uses of a reply past the cap to %s", async (_, watch) => {
      const stored = recs("a", 30);
      const { list } = await createLists(stored);
      const all = list("a");
      if (watch) all.onChange(() => {});
      expect((await all.retrieve()).records).toEqual(stored);
      if (watch) expect(all.getCached()?.records).toEqual(stored);
    });

    it("should keep the uses of a past read when another table passes the cap", async () => {
      const { other, list } = await createLists(recs("a", 12));
      const read = list("a");
      await read.retrieve();
      await scheduler.nextTask();
      other.set(recs("b", 11));
      await scheduler.nextTask();
      read.onChange(() => {});
      expect(read.getCached()?.records).toEqual(recs("a", 12));
    });

    it("should keep the uses of each reply that lands in one task", async () => {
      const prefixes = ["a", "b", "c", "d", "e", "f"];
      // Each reply lands a microtask after the one before it, as WebKit delivers them.
      const { list } = await createLists(
        prefixes.flatMap((prefix) => recs(prefix, 15)),
        async (prefix) => {
          for (let i = 0; i < prefixes.indexOf(prefix); i++) await Promise.resolve();
        },
      );
      const lists = prefixes.map(list);
      lists.forEach((l) => l.onChange(() => {}));
      await Promise.all(lists.map(async (l) => await l.retrieve()));
      expect(lists.map((l) => l.getCached()?.records)).toEqual(
        prefixes.map((prefix) => recs(prefix, 15)),
      );
    });
  });
});
