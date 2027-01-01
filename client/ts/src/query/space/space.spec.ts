// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { type record, scheduler, sleep, TimeSpan } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import {
  AccessDeniedError,
  AuthError,
  ExpiredLicenseError,
  LinkReleaseError,
  MissingLicenseError,
  NotFoundError,
} from "@/index";
import { query } from "@/query";
import { space } from "@/query/space";

const expectDeleted = <D extends query.Data>(
  value: query.Cached<D> | undefined,
): query.Deleted<D> => {
  if (!query.Deleted.matches<D>(value)) throw new Error("expected a deleted answer");
  return value;
};

interface Rec extends record.Keyed<string> {
  key: string;
  value: number;
}
const rec = (key: string, value: number): Rec => ({ key, value });

type Q = { k: string };
const qA: Q = { k: "a" };
const qB: Q = { k: "b" };

const newTable = () =>
  new query.Table<string, Rec>({ name: "documents", onError: () => {} });

/** Closes the space when its spec ends, so that no timer of it fires in a later one. */
const createSpace = <
  P extends query.Params,
  D extends query.Data,
  K extends string,
  V extends record.Keyed<K>,
>(
  config: space.Config<P, D, K, V>,
  hooks?: space.Hooks,
): space.Space<P, D, K, V> => {
  const created = new space.Space(config, hooks);
  onTestFinished(() => created.close());
  return created;
};

/** Rule-1 space: the query addresses one record by key; answers compose to
 *  that record's value. */
const singleSpace = (
  table: query.Table<string, Rec>,
  fetch: (query: Q) => Promise<string[]>,
  hooks?: space.Hooks,
) =>
  createSpace<Q, number, string, Rec>(
    {
      name: "thing",
      table,
      fetch,
      compose: (records) => records[0]?.value ?? 0,
      keyOf: (query) => query.k,
      single: true,
    },
    hooks,
  );

type SearchQ = { searchTerm: string };

/** A space of answers that only the Core computes. */
const searchSpace = (
  table: query.Table<string, Rec>,
  fetch: (query: SearchQ) => Promise<string[]>,
  hooks?: space.Hooks,
) =>
  createSpace<SearchQ, Rec[], string, Rec>(
    {
      name: "things",
      table,
      fetch,
      compose: (records) => records,
      serverFields: ["searchTerm"],
    },
    { teardownGrace: TimeSpan.seconds(5), ...hooks },
  );

describe("Answers", () => {
  describe("retrieve", () => {
    it("fetches on the first read and serves the cache while subscribed", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 7));
        return ["a"];
      });
      const answers = singleSpace(table, fetch);
      answers.onChange(qA, vi.fn());
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("refetches when nothing subscribes to the query", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 7));
        return ["a"];
      });
      const answers = singleSpace(table, fetch);
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("dedupes concurrent reads of the same query into one fetch", async () => {
      const table = newTable();
      let resolve: (keys: string[]) => void = () => {};
      const fetch = vi.fn(
        () =>
          new Promise<string[]>((r) => {
            resolve = r;
          }),
      );
      const answers = singleSpace(table, fetch);
      const [a, b] = [answers.retrieve(qA), answers.retrieve(qA)];
      table.set("a", rec("a", 3));
      resolve(["a"]);
      expect(await a).toEqual(3);
      expect(await b).toEqual(3);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("fetches separately for distinct queries", async () => {
      const table = newTable();
      const fetch = vi.fn(async ({ k }: Q) => {
        table.set(k, rec(k, k === "a" ? 1 : 2));
        return [k];
      });
      const answers = singleSpace(table, fetch);
      expect(await answers.retrieve(qA)).toEqual(1);
      expect(await answers.retrieve(qB)).toEqual(2);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("treats equivalent queries with key reorderings as the same query", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 7));
        return ["a"];
      });
      const answers = createSpace<Record<string, number>, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => records[0]?.value ?? 0,
        keyOf: () => "a",
      });
      answers.onChange({ a: 1, b: 2 }, vi.fn());
      await answers.retrieve({ a: 1, b: 2 });
      await answers.retrieve({ b: 2, a: 1 });
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("treats distinct Hashable instances of the same value as the same query", async () => {
      class Wrapper {
        constructor(private readonly v: number) {}
        hash(): string {
          return this.v.toString();
        }
      }
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 7));
        return ["a"];
      });
      const answers = createSpace<{ k: Wrapper }, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => records[0]?.value ?? 0,
        keyOf: () => "a",
      });
      answers.onChange({ k: new Wrapper(42) }, vi.fn());
      await answers.retrieve({ k: new Wrapper(42) });
      await answers.retrieve({ k: new Wrapper(42) });
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("isolates queries across separate instances", async () => {
      const tableA = newTable();
      const tableB = newTable();
      const a = singleSpace(tableA, async () => {
        tableA.set("a", rec("a", 1));
        return ["a"];
      });
      const b = singleSpace(tableB, async () => {
        tableB.set("a", rec("a", 2));
        return ["a"];
      });
      await a.retrieve(qA);
      expect(await b.retrieve(qA)).toEqual(2);
    });

    it("rejects with the fetch error", async () => {
      const answers = singleSpace(newTable(), async () => {
        throw new Error("boom");
      });
      await expect(answers.retrieve(qA)).rejects.toThrow("boom");
    });

    it("retries after a failed fetch instead of caching the error", async () => {
      const table = newTable();
      let calls = 0;
      const answers = singleSpace(table, async () => {
        calls++;
        if (calls === 1) throw new Error("boom");
        table.set("a", rec("a", 9));
        return ["a"];
      });
      await expect(answers.retrieve(qA)).rejects.toThrow("boom");
      expect(await answers.retrieve(qA)).toEqual(9);
    });

    it("retries a failed fetch on the next read while subscribed", async () => {
      const table = newTable();
      let calls = 0;
      const answers = singleSpace(table, async () => {
        calls++;
        if (calls === 1) throw new Error("boom");
        table.set("a", rec("a", 9));
        return ["a"];
      });
      answers.onChange(qA, vi.fn());
      await expect(answers.retrieve(qA)).rejects.toThrow("boom");
      expect(await answers.retrieve(qA)).toEqual(9);
    });

    it("starts streaming without letting it block the fetch", async () => {
      const table = newTable();
      const ensureStreaming = vi.fn(() => new Promise<void>(() => {}));
      const answers = singleSpace(
        table,
        async () => {
          table.set("a", rec("a", 1));
          return ["a"];
        },
        { ensureStreaming },
      );
      expect(await answers.retrieve(qA)).toEqual(1);
      expect(ensureStreaming).toHaveBeenCalledTimes(1);
    });

    it("should refetch every read of a subscribed query while unmaintained", async () => {
      const table = newTable();
      let maintained = true;
      let value = 1;
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", value));
        return ["a"];
      });
      const answers = singleSpace(table, fetch, { maintained: () => maintained });
      answers.onChange(qA, vi.fn());
      expect(await answers.retrieve(qA)).toEqual(1);
      value = 2;
      // maintained and streaming: the cached answer stands
      expect(await answers.retrieve(qA)).toEqual(1);
      maintained = false;
      // nothing feeds the table now, so the answer must be reconfirmed
      expect(await answers.retrieve(qA)).toEqual(2);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it.each([
      ["denied", AccessDeniedError],
      ["refused for a failed login", AuthError],
    ])("should stay silent when the change stream is %s", async (_, StreamError) => {
      const table = newTable();
      const onError = vi.fn();
      const answers = singleSpace(
        table,
        async () => {
          table.set("a", rec("a", 1));
          return ["a"];
        },
        {
          ensureStreaming: async () => {
            throw new StreamError("refused");
          },
          onError,
        },
      );
      expect(await answers.retrieve(qA)).toEqual(1);
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(onError).not.toHaveBeenCalled();
    });

    it.each([
      ["with a missing license", MissingLicenseError],
      ["with an expired license", ExpiredLicenseError],
      ["on another release", LinkReleaseError],
    ])(
      "should stay silent when a Core %s refuses the change stream",
      async (_, RefusalError) => {
        const table = newTable();
        const onError = vi.fn();
        const answers = singleSpace(
          table,
          async () => {
            table.set("a", rec("a", 1));
            return ["a"];
          },
          {
            ensureStreaming: async () => {
              throw new RefusalError("no license");
            },
            onError,
          },
        );
        expect(await answers.retrieve(qA)).toEqual(1);
        await sleep.sleep(TimeSpan.milliseconds(5));
        expect(onError).not.toHaveBeenCalled();
      },
    );
  });

  describe("getCached", () => {
    it("returns undefined for unfetched, in-flight, and failed queries", async () => {
      const table = newTable();
      let resolve: (keys: string[]) => void = () => {};
      const answers = singleSpace(
        table,
        () =>
          new Promise<string[]>((r) => {
            resolve = r;
          }),
      );
      expect(answers.getCached(qA)).toBeUndefined();
      const promise = answers.retrieve(qA);
      expect(answers.getCached(qA)).toBeUndefined();
      table.set("a", rec("a", 4));
      resolve(["a"]);
      await promise;
      expect(answers.getCached(qA)).toEqual(4);
    });

    it("returns a referentially stable answer between changes", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const off = answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      const first = answers.getCached(qA);
      expect(answers.getCached(qA)).toBe(first);
      off();
    });

    it("interns a composed answer while subscribed even when compose allocates", async () => {
      const table = newTable();
      const answers = createSpace<Q, number[], string, Rec>({
        name: "things",
        table,
        fetch: async () => {
          table.set("a", rec("a", 1));
          return ["a"];
        },
        compose: (records) => records.map((r) => r.value),
        matches: () => true,
      });
      const off = answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      const first = answers.getCached(qA);
      expect(answers.getCached(qA)).toBe(first);
      table.set("a", rec("a", 2));
      const second = answers.getCached(qA);
      expect(second).not.toBe(first);
      expect(second).toEqual([2]);
      off();
    });

    it("recomposes on every read once unsubscribed", async () => {
      const table = newTable();
      const answers = createSpace<Q, number[], string, Rec>({
        name: "things",
        table,
        fetch: async () => {
          table.set("a", rec("a", 1));
          return ["a"];
        },
        compose: (records) => records.map((r) => r.value),
        matches: () => true,
      });
      const off = answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      off();
      table.set("a", rec("a", 3));
      expect(answers.getCached(qA)).toEqual([3]);
    });

    it("resolves an exact-key query straight from the table without a live query", () => {
      const table = newTable();
      table.set("a", rec("a", 9));
      const fetch = vi.fn(async () => ["a"]);
      const answers = singleSpace(table, fetch);
      expect(answers.getCached(qA)).toEqual(9);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("composes an exact-key query without a live query again after a trigger table changes", () => {
      const table = newTable();
      const foreign = newTable();
      table.set("a", rec("a", 1));
      foreign.set("x", rec("x", 10));
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch: async () => ["a"],
        compose: (records) => mustAt(records, 0).value + (foreign.get("x")?.value ?? 0),
        keyOf: (q) => q.k,
        triggers: [query.trigger(foreign, () => ["a"])],
        single: true,
      });
      expect(answers.getCached(qA)).toEqual(11);
      foreign.set("x", rec("x", 20));
      expect(answers.getCached(qA)).toEqual(21);
    });

    it("resolves an exact-key query to deleted from a tombstone without a live query", () => {
      const table = newTable();
      table.set("a", rec("a", 9));
      table.delete("a");
      const answers = singleSpace(table, async () => ["a"]);
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(9);
    });

    it("produces a new answer object after a change", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      const first = answers.getCached(qA);
      table.set("a", rec("a", 2));
      const second = answers.getCached(qA);
      expect(second).not.toBe(first);
      expect(second).toEqual(2);
    });
  });

  describe("onChange", () => {
    it("fires with the new answer when the tracked entry changes", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.set("a", rec("a", 2));
      expect(handler).toHaveBeenCalledWith(2);
      expect(answers.getCached(qA)).toEqual(2);
    });

    it("composes setter updates against the previous entry", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 10));
        return ["a"];
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      table.set("a", (prev) => prev && { ...prev, value: prev.value + 5 });
      expect(answers.getCached(qA)).toEqual(15);
    });

    it("scopes notifications by query", async () => {
      const table = newTable();
      const answers = singleSpace(table, async ({ k }) => {
        table.set(k, rec(k, 1));
        return [k];
      });
      const aHandler = vi.fn();
      const bHandler = vi.fn();
      answers.onChange(qA, aHandler);
      answers.onChange(qB, bHandler);
      table.set("a", rec("a", 2));
      expect(aHandler).toHaveBeenCalledTimes(1);
      expect(bHandler).not.toHaveBeenCalled();
    });

    it("returns a destructor that removes the handler", () => {
      const table = newTable();
      const answers = singleSpace(table, async () => ["a"]);
      const handler = vi.fn();
      const other = vi.fn();
      answers.onChange(qA, other);
      const unsubscribe = answers.onChange(qA, handler);
      unsubscribe();
      table.set("a", rec("a", 2));
      expect(handler).not.toHaveBeenCalled();
      expect(other).toHaveBeenCalledTimes(1);
    });

    it("fires when a fetch settles the answer", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 8));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      expect(handler).toHaveBeenCalledWith(8);
    });

    it("does not fire on fetch failure", async () => {
      const answers = singleSpace(newTable(), async () => {
        throw new Error("boom");
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await expect(answers.retrieve(qA)).rejects.toThrow("boom");
      expect(handler).not.toHaveBeenCalled();
    });

    it("seeds an exact-key answer from an entry already in the table", async () => {
      const table = newTable();
      table.set("a", rec("a", 4));
      const fetch = vi.fn(async () => ["a"]);
      const answers = singleSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      expect(handler).toHaveBeenCalledWith(4);
      expect(answers.getCached(qA)).toEqual(4);
      expect(await answers.retrieve(qA)).toEqual(4);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("seeds an exact-key answer as deleted from a tombstoned entry", () => {
      const table = newTable();
      table.set("a", rec("a", 4));
      table.delete("a");
      const answers = singleSpace(table, async () => ["a"]);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toEqual(4);
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(4);
    });

    it("returns a subscribed exact-key answer to unfetched when its entry is evicted", async () => {
      const table = newTable();
      table.set("a", rec("a", 4));
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 7));
        return ["a"];
      });
      const answers = singleSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      table.evict("a");
      expect(handler).toHaveBeenLastCalledWith(undefined);
      expect(answers.getCached(qA)).toBeUndefined();
      // The record was never deleted, so the answer refetches instead of rejecting the
      // way a tombstoned one does.
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(fetch).toHaveBeenCalledOnce();
    });

    it("does not seed when the table has no entry for the key", () => {
      const table = newTable();
      const answers = singleSpace(table, async () => ["a"]);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      expect(handler).not.toHaveBeenCalled();
      expect(answers.getCached(qA)).toBeUndefined();
    });
  });

  describe("maintenance lifecycle", () => {
    it("maintains the answer until the last subscriber leaves", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = singleSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const offA = answers.onChange(qA, vi.fn());
      const offB = answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      expect(fetch).toHaveBeenCalledTimes(1);
      offA();
      await answers.retrieve(qA);
      expect(fetch).toHaveBeenCalledTimes(1);
      offB();
      await answers.retrieve(qA);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("resumes maintenance after a full unsubscribe and resubscribe", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = singleSpace(table, fetch);
      const off = answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      off();
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.set("a", rec("a", 2));
      expect(handler).toHaveBeenCalledWith(2);
    });
  });

  describe("teardown grace", () => {
    const GRACE = TimeSpan.milliseconds(40);
    const graceSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: { min: number }) => Promise<string[]>,
    ) =>
      createSpace<{ min: number }, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        { teardownGrace: GRACE },
      );

    it("skips the reconfirm refetch for a remount within the grace window", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 5));
        return ["a"];
      });
      const answers = graceSpace(table, fetch);
      const off = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      off();
      answers.onChange({ min: 3 }, vi.fn());
      // Past the refetch debounce: a scheduled reconfirm would have landed.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
    });

    it("patches membership from events that land during the grace window", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 5));
        return ["a"];
      });
      const answers = graceSpace(table, fetch);
      const off = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      off();
      table.set("b", rec("b", 7));
      answers.onChange({ min: 3 }, vi.fn());
      expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5), rec("b", 7)]);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("tears down after the grace window and reconfirms a changed answer on the next remount", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 5));
        return ["a"];
      });
      const answers = graceSpace(table, fetch);
      const off = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      off();
      // The sweep runs at half-grace cadence; well past the window by now.
      await sleep.sleep(TimeSpan.milliseconds(120));
      table.set("b", rec("b", 1));
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("leaves an idle answer stale instead of refetching it", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => []);
      const answers = createSpace<{ searchTerm: string }, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          serverFields: ["searchTerm"],
        },
        { teardownGrace: TimeSpan.seconds(5) },
      );
      const off = answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      off();
      table.set("a", rec("a", 1));
      // Past the refetch debounce: a scheduled refetch would have landed.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("refetches a stale idle answer on read", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => []);
      const answers = createSpace<{ searchTerm: string }, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          serverFields: ["searchTerm"],
        },
        { teardownGrace: TimeSpan.seconds(5) },
      );
      const off = answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      off();
      table.set("a", rec("a", 1));
      await sleep.sleep(TimeSpan.milliseconds(150));
      await answers.retrieve({ searchTerm: "x" });
      expect(fetch).toHaveBeenCalledTimes(2);
    });
  });

  describe("refetchMatching", () => {
    it("refetches only the subscribed answers that match", async () => {
      const table = newTable();
      const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => []);
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      answers.onChange({ searchTerm: "y" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      await answers.retrieve({ searchTerm: "y" });
      answers.refetchMatching((q) => q.searchTerm === "x");
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch.mock.calls.map(([q]) => q.searchTerm)).toEqual(["x", "y", "x"]);
    });

    it("refetches an idle answer on its next read", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => []);
      const answers = searchSpace(table, fetch);
      const off = answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      off();
      answers.refetchMatching(() => true);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      await answers.retrieve({ searchTerm: "x" });
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("leaves an answer that nothing maintains alone", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => []);
      const answers = searchSpace(table, fetch);
      await answers.retrieve({ searchTerm: "x" });
      answers.refetchMatching(() => true);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });
  });

  describe("entry coverage (covers)", () => {
    const coveringSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: Q) => Promise<string[]>,
      hooks?: space.Hooks,
    ) =>
      createSpace<Q, number, string, Rec>(
        {
          name: "thing",
          table,
          fetch,
          compose: (records) => records[0]?.value ?? 0,
          keyOf: (query) => query.k,
          covers: (record) => record.value > 0,
          single: true,
        },
        hooks,
      );

    it("does not answer from an entry that does not cover the query", () => {
      const table = newTable();
      table.set(rec("a", 0));
      const answers = coveringSpace(table, async () => ["a"]);
      expect(answers.getCached(qA)).toBeUndefined();
    });

    it("answers from an entry that covers the query", () => {
      const table = newTable();
      table.set(rec("a", 1));
      const answers = coveringSpace(table, async () => ["a"]);
      expect(answers.getCached(qA)).toEqual(1);
    });

    it("holds a fetched answer its entry does not cover", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const answers = coveringSpace(table, async () => ["a"]);
      await answers.retrieve(qA);
      expect(answers.getCached(qA)).toEqual(0);
    });

    it("delivers a deletion regardless of coverage", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const answers = coveringSpace(table, async () => ["a"]);
      table.delete("a");
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(0);
    });

    it("fetches for a subscriber instead of seeding from the entry", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const fetch = vi.fn(async () => {
        table.set(rec("a", 1));
        return ["a"];
      });
      const answers = coveringSpace(table, fetch);
      const seen: query.Cached<number>[] = [];
      const stop = answers.onChange(qA, (result) => {
        if (result !== undefined) seen.push(result);
      });
      await expect.poll(() => seen).toContain(1);
      expect(seen).not.toContain(0);
      expect(fetch).toHaveBeenCalledTimes(1);
      stop();
    });

    it("fetches when a subscriber gets an entry that does not cover it", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set(rec("a", 1));
        return ["a"];
      });
      const answers = coveringSpace(table, fetch);
      const seen: query.Cached<number>[] = [];
      const stop = answers.onChange(qA, (result) => {
        if (result !== undefined) seen.push(result);
      });
      table.set(rec("a", 0));
      await expect.poll(() => seen).toContain(1);
      expect(seen).not.toContain(0);
      stop();
    });

    it("shares one fetch between a subscriber and a read", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const fetch = vi.fn(async () => ["a"]);
      const answers = coveringSpace(table, fetch);
      const stop = answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      stop();
    });

    it("joins a subscriber's fetch from a read", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const { promise: held, resolve: release } = Promise.withResolvers<void>();
      const fetch = vi.fn(async () => {
        await held;
        return ["a"];
      });
      const answers = coveringSpace(table, fetch);
      const stop = answers.onChange(qA, () => {});
      await sleep.sleep(TimeSpan.milliseconds(150));
      const reading = answers.retrieve(qA);
      release();
      await reading;
      expect(fetch).toHaveBeenCalledTimes(1);
      stop();
    });

    it("retries a failed subscriber fetch without a report", async () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const table = newTable();
      table.set(rec("a", 0));
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockRejectedValueOnce(new Error("boom"))
        .mockResolvedValue(["a"]);
      const onError = vi.fn();
      const answers = createSpace<Q, number, string, Rec>(
        {
          name: "thing",
          table,
          fetch,
          compose: (records) => records[0]?.value ?? 0,
          keyOf: (query) => query.k,
          covers: (record) => record.value > 0,
          single: true,
        },
        { onError },
      );
      const stop = answers.onChange(qA, () => {});
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(2);
      await expect(answers.retrieve(qA)).resolves.toEqual(0);
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(onError).not.toHaveBeenCalled();
      stop();
    });

    it("reports a failed subscriber fetch once the retries run out", async () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const table = newTable();
      table.set(rec("a", 0));
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockRejectedValue(new Error("boom"));
      const onError = vi.fn();
      const answers = createSpace<Q, number, string, Rec>(
        {
          name: "thing",
          table,
          fetch,
          compose: (records) => records[0]?.value ?? 0,
          keyOf: (query) => query.k,
          covers: (record) => record.value > 0,
          single: true,
        },
        { onError },
      );
      const stop = answers.onChange(qA, () => {});
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1 + 2).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(onError).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(4).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(4);
      expect(onError).toHaveBeenCalledOnce();
      stop();
    });

    it("keeps retrying a failed subscriber fetch when a trigger refetches it", async () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const table = newTable();
      const foreign = newTable();
      table.set(rec("a", 0));
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockRejectedValue(new Error("boom"));
      const onError = vi.fn();
      const answers = createSpace<Q, number, string, Rec>(
        {
          name: "thing",
          table,
          fetch,
          compose: (records) => records[0]?.value ?? 0,
          keyOf: (query) => query.k,
          covers: (record) => record.value > 0,
          single: true,
          triggers: [query.trigger(foreign, () => "refetch")],
        },
        { onError },
      );
      const stop = answers.onChange(qA, () => {});
      await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(500).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(1);
      foreign.set("f", rec("f", 1));
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(8).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(4);
      expect(onError).toHaveBeenCalledOnce();
      stop();
    });

    it("does not report a subscriber fetch that finds the record deleted", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const onError = vi.fn();
      const answers = coveringSpace(
        table,
        async () =>
          await table.track(async (since) => {
            table.ingestDeletes(["a"], since);
            throw new NotFoundError("thing not found");
          }),
        { onError },
      );
      const stop = answers.onChange(qA, () => {});
      await expect(answers.retrieve(qA)).rejects.toThrow(NotFoundError);
      expect(onError).not.toHaveBeenCalled();
      stop();
    });

    it("reports a subscriber fetch that finds no record the table holds", async () => {
      const table = newTable();
      table.set(rec("a", 0));
      const onError = vi.fn();
      const answers = coveringSpace(
        table,
        async () => {
          throw new NotFoundError("thing not found");
        },
        { onError },
      );
      const stop = answers.onChange(qA, () => {});
      await expect(answers.retrieve(qA)).rejects.toThrow(NotFoundError);
      expect(onError).toHaveBeenCalledTimes(1);
      stop();
    });

    it("leaves an entry written during a fetch to that fetch", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        await scheduler.nextTask();
        table.set(rec("a", 0));
        return ["a"];
      });
      const answers = coveringSpace(table, fetch);
      const stop = answers.onChange(qA, () => {});
      await answers.retrieve(qA);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      stop();
    });

    it("keeps notifying a ready query that its entry no longer covers", async () => {
      const table = newTable();
      table.set(rec("a", 1));
      const answers = coveringSpace(table, async () => ["a"]);
      const seen: query.Cached<number>[] = [];
      const stop = answers.onChange(qA, (result) => {
        if (result !== undefined) seen.push(result);
      });
      table.set(rec("a", 0));
      expect(seen.at(-1)).toEqual(0);
      stop();
    });

    describe("after an unmaintained gap", () => {
      // The fetch answers with the server's current value, which the table never
      // receives while nothing maintains the query.
      const gapSpace = (table: query.Table<string, Rec>) => {
        const server = { value: 0 };
        const fetch = vi.fn(async () => {
          table.set(rec("a", server.value));
          return ["a"];
        });
        const answers = coveringSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
        return { server, fetch, answers };
      };

      it("refetches a changed uncovered answer for a new subscriber", async () => {
        const table = newTable();
        table.set(rec("a", 0));
        const { server, fetch, answers } = gapSpace(table);
        const stop = answers.onChange(qA, () => {});
        await answers.retrieve(qA);
        stop();
        server.value = -1;
        table.set(rec("b", 1));
        const seen: query.Cached<number>[] = [];
        const stopAgain = answers.onChange(qA, (result) => {
          if (result !== undefined) seen.push(result);
        });
        await expect.poll(() => answers.getCached(qA)).toEqual(-1);
        expect(seen.at(-1)).toEqual(-1);
        expect(fetch).toHaveBeenCalledTimes(2);
        stopAgain();
      });

      it("does not refetch an unchanged uncovered answer for a new subscriber", async () => {
        const table = newTable();
        table.set(rec("a", 0));
        const { fetch, answers } = gapSpace(table);
        const stop = answers.onChange(qA, () => {});
        await answers.retrieve(qA);
        stop();
        const stopAgain = answers.onChange(qA, () => {});
        // Past the refetch debounce: a scheduled reconfirm would have landed.
        await sleep.sleep(TimeSpan.milliseconds(150));
        expect(fetch).toHaveBeenCalledTimes(1);
        stopAgain();
      });

      it("refetches an uncovered answer for a new read", async () => {
        const table = newTable();
        table.set(rec("a", 0));
        const { server, fetch, answers } = gapSpace(table);
        const stop = answers.onChange(qA, () => {});
        await answers.retrieve(qA);
        stop();
        server.value = -1;
        await expect(answers.retrieve(qA)).resolves.toEqual(-1);
        expect(fetch).toHaveBeenCalledTimes(2);
      });

      it("does not refetch a covered answer for a new subscriber", async () => {
        const table = newTable();
        table.set(rec("a", 1));
        const { fetch, answers } = gapSpace(table);
        answers.onChange(qA, () => {})();
        const stop = answers.onChange(qA, () => {});
        // Past the refetch debounce: a scheduled reconfirm would have landed.
        await sleep.sleep(TimeSpan.milliseconds(150));
        expect(fetch).not.toHaveBeenCalled();
        expect(answers.getCached(qA)).toEqual(1);
        stop();
      });
    });
  });

  describe("deletion", () => {
    it("delivers the corpse through onChange and getCached", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 6));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.delete("a");
      expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toEqual(6);
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(6);
    });

    it("flips back to changed when the record is re-set", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 6));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.delete("a");
      table.set("a", rec("a", 7));
      expect(handler).toHaveBeenLastCalledWith(7);
      expect(answers.getCached(qA)).toEqual(7);
    });

    it("invalidates when there is no corpse to retain", () => {
      const table = newTable();
      const answers = singleSpace(table, async () => ["a"]);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      table.delete("a");
      expect(handler).toHaveBeenCalledWith(undefined);
      expect(answers.getCached(qA)).toBeUndefined();
    });

    it("rejects retrieve with NotFoundError when the record is deleted mid-fetch", async () => {
      const table = newTable();
      let release: () => void = () => {};
      const answers = singleSpace(table, async () => {
        await new Promise<void>((resolve) => (release = resolve));
        return ["a"];
      });
      table.set("a", rec("a", 6));
      const read = answers.retrieve(qA);
      table.delete("a");
      release();
      await expect(read).rejects.toSatisfy((e) => NotFoundError.matches(e));
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(6);
    });

    it("rejects retrieve with NotFoundError for a deleted answer", async () => {
      const table = newTable();
      const answers = singleSpace(table, async () => {
        table.set("a", rec("a", 6));
        return ["a"];
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      table.delete("a");
      await expect(answers.retrieve(qA)).rejects.toSatisfy((e) =>
        NotFoundError.matches(e),
      );
    });
  });

  describe("invalidation", () => {
    /** Rule-2 single space: matches admits records with value < 100. */
    const evictingSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: Q) => Promise<string[]>,
    ) =>
      createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => records[0]?.value ?? 0,
        matches: (r) => r.value < 100,
        single: true,
      });

    it("invalidates, notifies with undefined, and refetches on next read", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = evictingSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      // The entry stops matching; single-space eviction with a live entry
      // invalidates instead of composing an empty answer.
      table.set("a", rec("a", 100));
      expect(handler).toHaveBeenLastCalledWith(undefined);
      expect(answers.getCached(qA)).toBeUndefined();
      await answers.retrieve(qA);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("invalidates and refetches when a second record matches", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = evictingSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.set("b", rec("b", 2));
      expect(handler).toHaveBeenLastCalledWith(undefined);
      expect(answers.getCached(qA)).toBeUndefined();
      await answers.retrieve(qA);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    // Regression: a second match that raced the fetch left the answer unfetched, and
    // the fetch returned its stale key, so the caller never saw the ambiguity.
    it("refetches when a second record matches while the fetch is in flight", async () => {
      const table = newTable();
      let release = (_: string[]): void => {};
      const fetch = vi.fn(async (_: Q): Promise<string[]> => {
        throw new Error("found 2 things");
      });
      fetch.mockImplementationOnce(async () => {
        table.set("a", rec("a", 1));
        return await new Promise<string[]>((resolve) => (release = resolve));
      });
      const answers = evictingSpace(table, fetch);
      answers.onChange(qA, vi.fn());
      const pending = answers.retrieve(qA);
      table.set("b", rec("b", 2));
      release(["a"]);
      await expect(pending).rejects.toThrow("found 2 things");
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("flips to deleted when the last member's entry is tombstoned", async () => {
      const table = newTable();
      const answers = evictingSpace(table, async () => {
        table.set("a", rec("a", 6));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.delete("a");
      expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toEqual(6);
    });

    it("empties a one-record answer when a refetch finds nothing", async () => {
      const table = newTable();
      const foreign = newTable();
      let found = true;
      const fetch = vi.fn(async () => {
        if (!found) throw new NotFoundError("thing not found");
        table.ingest("a", rec("a", 6));
        return ["a"];
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      found = false;
      foreign.set("f", rec("f", 1));
      await expect.poll(() => answers.getCached(qA)).toBeUndefined();
      const [result, error] = handler.mock.lastCall ?? [];
      expect(result).toBeUndefined();
      expect(NotFoundError.matches(error)).toBe(true);
      await expect(answers.retrieve(qA)).rejects.toThrow(NotFoundError);
    });

    // The Core answers NotFound for a record that an optimistic create has written to
    // the table but not yet committed, so the entry must stay.
    it("keeps the table entry of a keyed answer when a refetch finds nothing", async () => {
      const table = newTable();
      const foreign = newTable();
      const fetch = vi.fn(async (): Promise<string[]> => {
        throw new NotFoundError("thing not found");
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        keyOf: (q) => q.k,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      table.set("a", rec("a", 6));
      answers.onChange(qA, vi.fn());
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBeGreaterThan(0);
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(table.status("a")).toEqual("present");
      expect(answers.getCached(qA)).toEqual(6);
    });

    it("keeps a deleted one-record answer when a refetch finds nothing", async () => {
      const table = newTable();
      const foreign = newTable();
      let found = true;
      const fetch = vi.fn(async () => {
        if (!found) throw new NotFoundError("thing not found");
        table.set("a", rec("a", 6));
        return ["a"];
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        matches: (r) => r.value < 100,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.delete("a");
      expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toEqual(6);
      const notified = handler.mock.calls.length;
      found = false;
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await expect(mustAt(fetch.mock.results, 1).value).rejects.toThrow(NotFoundError);
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(handler).toHaveBeenCalledTimes(notified);
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(6);
    });

    it("refetches when a change races a refetch that finds nothing", async () => {
      const table = newTable();
      const foreign = newTable();
      const { promise: gate, resolve } = Promise.withResolvers<void>();
      const fetch = vi.fn(async () => {
        table.ingest("a", rec("a", 7));
        return ["a"];
      });
      fetch.mockImplementationOnce(async () => {
        table.ingest("a", rec("a", 6));
        return ["a"];
      });
      fetch.mockImplementationOnce(async () => {
        await gate;
        throw new NotFoundError("thing not found");
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        matches: (r) => r.value < 100,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.set("a", rec("a", 7));
      resolve();
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      await expect.poll(() => answers.getCached(qA)).toEqual(7);
    });

    it("fetches again when the record is deleted while absent during the fetch", async () => {
      const table = newTable();
      let deleted = false;
      const fetch = vi.fn(
        async (q: Q) =>
          await table.track(async (since) => {
            if (deleted) throw new NotFoundError("gone");
            deleted = true;
            table.delete(q.k);
            table.ingest("a", rec("a", 6), { since });
            return ["a"];
          }),
      );
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        keyOf: (q) => q.k,
        single: true,
      });
      await expect(answers.retrieve(qA)).rejects.toThrow(NotFoundError);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("refetches again when the record is deleted while absent during a refetch", async () => {
      const table = newTable();
      const foreign = newTable();
      let calls = 0;
      const fetch = vi.fn(
        async (q: Q) =>
          await table.track(async (since) => {
            calls++;
            if (calls === 1) return [];
            if (calls === 2) {
              table.delete(q.k);
              table.ingest("a", rec("a", 6), { since });
              return ["a"];
            }
            table.ingest("a", rec("a", 7), { since });
            return ["a"];
          }),
      );
      const answers = createSpace<Q, number | undefined, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => records[0]?.value,
        keyOf: (q) => q.k,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      expect(await answers.retrieve(qA)).toBeUndefined();
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      await expect.poll(() => answers.getCached(qA)).toEqual(7);
      expect(handler).toHaveBeenLastCalledWith(7);
    });

    it("answers deleted when the record is deleted while a refetch is in flight", async () => {
      const table = newTable();
      const foreign = newTable();
      let gate = Promise.resolve();
      const fetch = vi.fn(async () => {
        await gate;
        table.ingest("a", rec("a", 6));
        return ["a"];
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => mustAt(records, 0).value,
        keyOf: (q) => q.k,
        single: true,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      const { promise, resolve } = Promise.withResolvers<void>();
      gate = promise;
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.delete("a");
      resolve();
      await mustAt(fetch.mock.results, 1).value;
      expect(expectDeleted(answers.getCached(qA)).corpse).toEqual(6);
      expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toEqual(6);
    });

    it("revives a deleted answer when a new record matches", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 6));
        return ["a"];
      });
      const answers = evictingSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      await answers.retrieve(qA);
      table.delete("a");
      table.set("b", rec("b", 7));
      expect(handler).toHaveBeenLastCalledWith(7);
      expect(await answers.retrieve(qA)).toEqual(7);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("does not notify while the query is unfetched", () => {
      const table = newTable();
      const answers = evictingSpace(table, async () => []);
      const handler = vi.fn();
      answers.onChange(qA, handler);
      table.set("z", rec("z", 1));
      expect(handler).not.toHaveBeenCalled();
    });
  });

  describe("membership (rule 2)", () => {
    type ListQ = { min: number };
    const listSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: ListQ) => Promise<string[]>,
      hooks?: space.Hooks,
    ) =>
      createSpace<ListQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        hooks,
      );

    it("admits a record that starts matching the query", async () => {
      const table = newTable();
      const answers = listSpace(table, async () => {
        table.set("a", rec("a", 5));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      table.set("b", rec("b", 4));
      expect(handler).toHaveBeenLastCalledWith([rec("a", 5), rec("b", 4)]);
    });

    it("refetches for a record that matches cannot decide", async () => {
      const table = newTable();
      let members: Rec[] = [];
      const fetch = vi.fn(async () => {
        table.set(members);
        return members.map(({ key }) => key);
      });
      const answers = createSpace<ListQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        matches: (r, q) => (r.value < 0 ? null : r.value >= q.min),
      });
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      members = [rec("a", -1)];
      table.set("a", rec("a", -1));
      expect(answers.getCached({ min: 3 })).toEqual([]);
      await expect.poll(() => answers.getCached({ min: 3 })).toEqual([rec("a", -1)]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("notifies an edit to a member that matches cannot decide", async () => {
      const table = newTable();
      const answers = createSpace<ListQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch: async () => {
          table.set("a", rec("a", 5));
          return ["a"];
        },
        compose: (records) => records,
        matches: (r, q) => (r.value < 0 ? null : r.value >= q.min),
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      table.set("a", rec("a", -1));
      expect(handler).toHaveBeenLastCalledWith([rec("a", -1)]);
    });

    // Regression: membership is patched from table events, and an unmaintained
    // query received none, so a member that appeared during the gap is missing
    // from the answer a remount is served.
    it("refetches an answer that settled before an unmaintained gap", async () => {
      const table = newTable();
      let members: Rec[] = [];
      const fetch = vi.fn(async () => {
        table.ingest(members);
        return members.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      expect(await answers.retrieve({ min: 3 })).toEqual([]);
      unsubscribe();
      members = [rec("a", 5)];
      table.set(members);
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
    });

    // Regression: a plain read settles an answer that no maintenance watched, so a
    // member that appeared before the first subscriber was missing from its answer.
    it("refetches an answer read before the first subscriber", async () => {
      const table = newTable();
      let members: Rec[] = [];
      const fetch = vi.fn(async () => {
        table.ingest(members);
        return members.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch);
      expect(await answers.retrieve({ min: 3 })).toEqual([]);
      members = [rec("a", 5)];
      table.set(members);
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
    });

    it("fetches a read that beats the refetch after an unmaintained gap", async () => {
      const table = newTable();
      let members: Rec[] = [];
      const fetch = vi.fn(async () => {
        table.ingest(members);
        return members.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      expect(await answers.retrieve({ min: 3 })).toEqual([]);
      unsubscribe();
      members = [rec("a", 5)];
      table.set(members);
      answers.onChange({ min: 3 }, vi.fn());
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5)]);
    });

    it("cancels the refetch after an unmaintained gap when a read fetches", async () => {
      const table = newTable();
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockResolvedValueOnce([])
        .mockImplementationOnce(async () => {
          await sleep.sleep(TimeSpan.milliseconds(250));
          table.ingest([rec("a", 5)]);
          return ["a"];
        })
        .mockRejectedValue(new Error("refetch failed"));
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      unsubscribe();
      table.set("b", rec("b", 1));
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5)]);
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
      expect(handler).toHaveBeenLastCalledWith([rec("a", 5)]);
    });

    it("fetches once when the table did not change between the read and the first subscriber", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      const fetch = vi.fn(async () => {
        table.ingest("a", rec("a", 5));
        return ["a"];
      });
      const answers = listSpace(table, fetch);
      await answers.retrieve({ min: 3 });
      answers.onChange({ min: 3 }, vi.fn());
      // Past the refetch debounce: a scheduled reconfirm would have landed.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("refetches an answer a watched table changed before the first subscriber", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      const foreign = newTable();
      const fetch = vi.fn(async () => {
        table.ingest("a", rec("a", 5));
        return ["a"];
      });
      const answers = createSpace<ListQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        matches: (r, q) => r.value >= q.min,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      await answers.retrieve({ min: 3 });
      foreign.set("f", rec("f", 1));
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("refetches an answer that settled before change delivery was live", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      let epoch = 0;
      const fetch = vi.fn(async () => {
        table.ingest("a", rec("a", 5));
        return ["a"];
      });
      const answers = listSpace(table, fetch, { epoch: () => epoch });
      await answers.retrieve({ min: 3 });
      epoch = 1;
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("refetches an answer that a write raced before the first subscriber", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      let members = [rec("a", 5)];
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const fetch = vi.fn(async () => {
        const read = members;
        await gate;
        table.ingest(read);
        return read.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch);
      const answer = answers.retrieve({ min: 3 });
      members = [rec("a", 5), rec("b", 5)];
      table.set("b", rec("b", 5));
      release();
      expect(await answer).toEqual([rec("a", 5)]);
      answers.onChange({ min: 3 }, vi.fn());
      await expect
        .poll(() => answers.getCached({ min: 3 }))
        .toEqual([rec("a", 5), rec("b", 5)]);
    });

    it("refetches an answer that another read changed before the first subscriber", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      const fetch = vi.fn(async () => table.keys());
      const answers = listSpace(table, fetch);
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5)]);
      table.ingest("b", rec("b", 5));
      answers.onChange({ min: 3 }, vi.fn());
      await expect
        .poll(() => answers.getCached({ min: 3 }))
        .toEqual([rec("a", 5), rec("b", 5)]);
    });

    it("refetches when a write raced a read that the first subscriber joins", async () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      let members = [rec("a", 5)];
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const fetch = vi.fn(async () => {
        const read = members;
        await gate;
        table.ingest(read);
        return read.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch);
      const answer = answers.retrieve({ min: 3 });
      members = [rec("a", 5), rec("b", 5)];
      table.set("b", rec("b", 5));
      answers.onChange({ min: 3 }, vi.fn());
      release();
      expect(await answer).toEqual([rec("a", 5)]);
      await expect
        .poll(() => answers.getCached({ min: 3 }))
        .toEqual([rec("a", 5), rec("b", 5)]);
    });

    it("fetches a read made while a reconfirm runs", async () => {
      const table = newTable();
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockImplementationOnce(async () => [])
        .mockImplementationOnce(async () => {
          await sleep.sleep(TimeSpan.milliseconds(250));
          return ["a"];
        })
        .mockImplementation(async () => ["a"]);
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      expect(await answers.retrieve({ min: 3 })).toEqual([]);
      unsubscribe();
      table.set("a", rec("a", 5));
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5)]);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("fetches once for a subscriber that joins a read that reconfirms the answer", async () => {
      const table = newTable();
      let members: Rec[] = [];
      const fetch = vi.fn(async () => {
        const read = members;
        await sleep.sleep(TimeSpan.milliseconds(50));
        table.ingest(read);
        return read.map(({ key }) => key);
      });
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      unsubscribe();
      members = [rec("a", 5)];
      table.set(members);
      answers.onChange({ min: 3 }, vi.fn());
      const answer = answers.retrieve({ min: 3 });
      answers.onChange({ min: 3 }, vi.fn());
      expect(await answer).toEqual([rec("a", 5)]);
      // Past the refetch debounce: a queued refetch would have run.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("fetches a read after a refetch that a change asked for failed", async () => {
      const table = newTable();
      const foreign = newTable();
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockImplementationOnce(async () => {
          table.ingest("a", rec("a", 5));
          return ["a"];
        })
        .mockRejectedValueOnce(new Error("refetch failed"))
        .mockImplementation(async () => {
          table.ingest([rec("a", 5), rec("b", 5)]);
          return ["a", "b"];
        });
      const answers = createSpace<ListQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        matches: (r, q) => r.value >= q.min,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      answers.onChange({ min: 3 }, vi.fn());
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5)]);
      foreign.set("f", rec("f", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5), rec("b", 5)]);
    });

    it("fetches a read after a reconfirm that failed", async () => {
      const table = newTable();
      const fetch = vi
        .fn<() => Promise<string[]>>()
        .mockImplementationOnce(async () => {
          table.ingest("a", rec("a", 5));
          return ["a"];
        })
        .mockRejectedValueOnce(new Error("refetch failed"))
        .mockImplementation(async () => {
          table.ingest([rec("a", 5), rec("b", 5)]);
          return ["a", "b"];
        });
      const answers = listSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      unsubscribe();
      table.set("c", rec("c", 1));
      answers.onChange({ min: 3 }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(await answers.retrieve({ min: 3 })).toEqual([rec("a", 5), rec("b", 5)]);
    });

    // Regression: membership is patched only on a ready query, so a record that
    // started matching while the first fetch was in flight was dropped, and the
    // settling fetch then wrote its own keys over the answer.
    it("admits a record that starts matching while the first fetch is in flight", async () => {
      const table = newTable();
      let release!: (keys: string[]) => void;
      const answers = listSpace(
        table,
        async () => await new Promise<string[]>((resolve) => (release = resolve)),
      );
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      const pending = answers.retrieve({ min: 3 });
      table.set("a", rec("a", 5));
      release([]);
      // A caller that writes the awaited answer back loses the record.
      expect(await pending).toEqual([rec("a", 5)]);
      expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
      // patching the answer without announcing it leaves subscribers blind
      expect(handler).toHaveBeenLastCalledWith([rec("a", 5)]);
    });

    it("evicts a record that stops matching while the first fetch is in flight", async () => {
      const table = newTable();
      let release!: (keys: string[]) => void;
      const answers = listSpace(table, async () => {
        table.set("a", rec("a", 5));
        return await new Promise<string[]>((resolve) => (release = resolve));
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      const pending = answers.retrieve({ min: 3 });
      table.set("a", rec("a", 1));
      release(["a"]);
      expect(await pending).toEqual([]);
      expect(answers.getCached({ min: 3 })).toEqual([]);
    });

    it("evicts a record that stops matching the query", async () => {
      const table = newTable();
      const answers = listSpace(table, async () => {
        table.set([rec("a", 5), rec("b", 4)]);
        return ["a", "b"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      table.set("a", rec("a", 1));
      expect(handler).toHaveBeenLastCalledWith([rec("b", 4)]);
    });

    it("notifies when a member's content changes without membership change", async () => {
      const table = newTable();
      const answers = listSpace(table, async () => {
        table.set("a", rec("a", 5));
        return ["a"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      table.set("a", rec("a", 6));
      expect(handler).toHaveBeenLastCalledWith([rec("a", 6)]);
    });

    it("appends admitted members in event order", async () => {
      const table = newTable();
      const answers = listSpace(table, async () => {
        table.set("b", rec("b", 2));
        return ["b"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 0 }, handler);
      await answers.retrieve({ min: 0 });
      table.set("a", rec("a", 3));
      table.set("c", rec("c", 1));
      expect(handler).toHaveBeenLastCalledWith([rec("b", 2), rec("a", 3), rec("c", 1)]);
    });
  });

  describe("exact-keys read-through (keysOf)", () => {
    type KeysQ = { keys: string[]; minSize?: number };
    const keysSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: KeysQ) => Promise<string[]>,
      hooks?: space.Hooks,
    ) =>
      createSpace<KeysQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          keysOf: (q) => (q.minSize == null ? q.keys : null),
          matches: (r, q) =>
            q.keys.includes(r.key) && (q.minSize == null || r.value >= q.minSize),
        },
        hooks,
      );

    it("composes getCached from cached entries in params order without a fetch", () => {
      const table = newTable();
      table.set([rec("b", 2), rec("a", 1)]);
      const fetch = vi.fn(async () => ["a", "b"]);
      const answers = keysSpace(table, fetch);
      expect(answers.getCached({ keys: ["a", "b"] })).toEqual([
        rec("a", 1),
        rec("b", 2),
      ]);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("returns undefined when any key is unknown", () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      const answers = keysSpace(table, async () => []);
      expect(answers.getCached({ keys: ["a", "x"] })).toBeUndefined();
    });

    it("omits tombstoned members to match the fetch answer", () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      table.delete("b");
      const answers = keysSpace(table, async () => []);
      expect(answers.getCached({ keys: ["a", "b"] })).toEqual([rec("a", 1)]);
      table.delete("a");
      expect(answers.getCached({ keys: ["a", "b"] })).toEqual([]);
    });

    it("dedupes repeated keys", () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      const answers = keysSpace(table, async () => []);
      expect(answers.getCached({ keys: ["a", "a"] })).toEqual([rec("a", 1)]);
    });

    it("does not compose when the query carries a non-keys field", () => {
      const table = newTable();
      table.set("a", rec("a", 5));
      const answers = keysSpace(table, async () => []);
      expect(answers.getCached({ keys: ["a"], minSize: 1 })).toBeUndefined();
    });

    it("returns a referentially stable answer across reads", () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      const answers = keysSpace(table, async () => []);
      const first = answers.getCached({ keys: ["a", "b"] });
      expect(answers.getCached({ keys: ["a", "b"] })).toBe(first);
    });

    it("seeds a subscribed query from entries already in the table", async () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      const fetch = vi.fn(async () => ["a", "b"]);
      const answers = keysSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ keys: ["a", "b"] }, handler);
      expect(handler).toHaveBeenCalledWith([rec("a", 1), rec("b", 2)]);
      expect(await answers.retrieve({ keys: ["a", "b"] })).toEqual([
        rec("a", 1),
        rec("b", 2),
      ]);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("maintains a seeded answer through member changes", () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      const answers = keysSpace(table, async () => []);
      const handler = vi.fn();
      answers.onChange({ keys: ["a", "b"] }, handler);
      table.set("a", rec("a", 9));
      expect(handler).toHaveBeenLastCalledWith([rec("a", 9), rec("b", 2)]);
      table.delete("b");
      expect(handler).toHaveBeenLastCalledWith([rec("a", 9)]);
      table.set("b", rec("b", 3));
      expect(handler).toHaveBeenLastCalledWith([rec("a", 9), rec("b", 3)]);
    });

    it("does not seed while any key is unknown", () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      const answers = keysSpace(table, async () => []);
      const handler = vi.fn();
      answers.onChange({ keys: ["a", "x"] }, handler);
      expect(handler).not.toHaveBeenCalled();
      // The query stays unfetched, so member events do not notify.
      table.set("a", rec("a", 2));
      expect(handler).not.toHaveBeenCalled();
    });

    it("reset flips a seeded answer to unfetched and notifies undefined", () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      const answers = keysSpace(table, async () => []);
      const handler = vi.fn();
      answers.onChange({ keys: ["a"] }, handler);
      expect(handler).toHaveBeenCalledWith([rec("a", 1)]);
      answers.reset();
      expect(handler).toHaveBeenLastCalledWith(undefined);
    });

    it("reconfirms a seeded answer after an unmaintained gap", async () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      const fetch = vi.fn(async () => ["a"]);
      const answers = keysSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const off = answers.onChange({ keys: ["a"] }, vi.fn());
      off();
      answers.onChange({ keys: ["a"] }, vi.fn());
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
    });
  });

  describe("batched delivery", () => {
    type ListQ = { min: number };
    const countingSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: ListQ) => Promise<string[]>,
    ) => {
      const composes = vi.fn((records: Rec[]) => records);
      const answers = createSpace<ListQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: composes,
        matches: (r, q) => r.value >= q.min,
      });
      return { answers, composes };
    };

    it("notifies once for a multi-record set touching several members", async () => {
      const table = newTable();
      const { answers } = countingSpace(table, async () => {
        table.set([rec("a", 5), rec("b", 6), rec("c", 7)]);
        return ["a", "b", "c"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      handler.mockClear();
      table.set([rec("a", 8), rec("b", 9), rec("c", 10)]);
      expect(handler).toHaveBeenCalledTimes(1);
      expect(handler).toHaveBeenLastCalledWith([
        rec("a", 8),
        rec("b", 9),
        rec("c", 10),
      ]);
    });

    it("composes the answer once per batch", async () => {
      const table = newTable();
      const { answers, composes } = countingSpace(table, async () => {
        table.set([rec("a", 5), rec("b", 6)]);
        return ["a", "b"];
      });
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      composes.mockClear();
      table.set([rec("a", 7), rec("b", 8)]);
      expect(composes).toHaveBeenCalledTimes(1);
    });

    it("applies mixed admissions and evictions in one notification", async () => {
      const table = newTable();
      const { answers } = countingSpace(table, async () => {
        table.set([rec("a", 5), rec("b", 4)]);
        return ["a", "b"];
      });
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      await answers.retrieve({ min: 3 });
      handler.mockClear();
      table.set([rec("a", 1), rec("c", 7)]);
      expect(handler).toHaveBeenCalledTimes(1);
      expect(handler).toHaveBeenLastCalledWith([rec("b", 4), rec("c", 7)]);
    });

    it("coalesces a batch deferred behind an in-flight fetch", async () => {
      const table = newTable();
      let release!: (keys: string[]) => void;
      const { answers } = countingSpace(
        table,
        async () => await new Promise<string[]>((resolve) => (release = resolve)),
      );
      const handler = vi.fn();
      answers.onChange({ min: 3 }, handler);
      const pending = answers.retrieve({ min: 3 });
      table.set([rec("a", 5), rec("b", 6)]);
      release([]);
      await pending;
      expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5), rec("b", 6)]);
      expect(handler).toHaveBeenCalledTimes(1);
      expect(handler).toHaveBeenLastCalledWith([rec("a", 5), rec("b", 6)]);
    });
  });

  describe("limited queries (rule 2)", () => {
    type LimitQ = { min: number; limit?: number; searchTerm?: string };
    const limitSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: LimitQ) => Promise<string[]>,
    ) =>
      createSpace<LimitQ, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        matches: (r, q) => r.value >= q.min,
        serverFields: ["limit", "searchTerm"],
      });
    const fetchOf = (table: query.Table<string, Rec>, members: Rec[]) =>
      vi.fn(async () => {
        table.set(members);
        return members.map(({ key }) => key);
      });

    it("admits a match below the limit without refetching", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      const answers = limitSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ min: 3, limit: 2 }, handler);
      await answers.retrieve({ min: 3, limit: 2 });
      table.set("b", rec("b", 4));
      expect(handler).toHaveBeenLastCalledWith([rec("a", 5), rec("b", 4)]);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("admits matches only up to the limit", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 2 }, vi.fn());
      await answers.retrieve({ min: 3, limit: 2 });
      table.set([rec("b", 4), rec("c", 6)]);
      expect(answers.getCached({ min: 3, limit: 2 })).toEqual([
        rec("a", 5),
        rec("b", 4),
      ]);
    });

    it("ignores a new match once the answer is full", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ min: 3, limit: 2 }, handler);
      await answers.retrieve({ min: 3, limit: 2 });
      handler.mockClear();
      table.set("c", rec("c", 6));
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(handler).not.toHaveBeenCalled();
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("evicts a member below the limit without refetching", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ min: 3, limit: 3 }, handler);
      await answers.retrieve({ min: 3, limit: 3 });
      table.set("a", rec("a", 1));
      expect(handler).toHaveBeenLastCalledWith([rec("b", 4)]);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("evicts a member of a full answer, then refetches to fill its slot", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ min: 3, limit: 2 }, handler);
      await answers.retrieve({ min: 3, limit: 2 });
      fetch.mockImplementation(async () => {
        table.set("c", rec("c", 6));
        return ["b", "c"];
      });
      table.set("a", rec("a", 1));
      expect(handler).toHaveBeenLastCalledWith([rec("b", 4)]);
      await expect
        .poll(() => handler.mock.lastCall?.[0])
        .toEqual([rec("b", 4), rec("c", 6)]);
    });

    it("does not refetch when a match fills a vacated slot", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 2 }, vi.fn());
      await answers.retrieve({ min: 3, limit: 2 });
      table.set([rec("a", 1), rec("c", 6)]);
      expect(answers.getCached({ min: 3, limit: 2 })).toEqual([
        rec("b", 4),
        rec("c", 6),
      ]);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("refetches again when a vacated answer changes during its refetch", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 2 }, vi.fn());
      await answers.retrieve({ min: 3, limit: 2 });
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      fetch.mockImplementationOnce(async () => {
        await gate;
        return ["b"];
      });
      table.set("a", rec("a", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      fetch.mockImplementation(async () => {
        table.set([rec("c", 6), rec("d", 7)]);
        return ["c", "d"];
      });
      table.set("b", rec("b", 1));
      release();
      await expect
        .poll(() => answers.getCached({ min: 3, limit: 2 }))
        .toEqual([rec("c", 6), rec("d", 7)]);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("applies a change that raced a refetch over its answer", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      let bump = (_: number): void => {};
      const answers = createSpace<LimitQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        { onEpoch: (callback) => ((bump = callback), () => {}) },
      );
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      const refetched = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await refetched.promise);
      bump(2);
      table.set("b", rec("b", 2));
      refetched.resolve(["a", "b"]);
      await expect.poll(() => answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
    });

    it("refetches a maintained answer on a miss", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      let miss = (): void => {};
      const answers = createSpace<LimitQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        { onMissed: (callback) => ((miss = callback), () => {}) },
      );
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      miss();
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("shows a create that a miss dropped when a closed view reopens", async () => {
      const table = newTable();
      const members = [rec("a", 5)];
      const fetch = vi.fn(async ({ min }: LimitQ) => {
        const found = min === 1 ? [rec("a", 5)] : [...members];
        table.set(found);
        return found.map(({ key }) => key);
      });
      let miss = (): void => {};
      const answers = createSpace<LimitQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        {
          onMissed: (callback) => ((miss = callback), () => {}),
          teardownGrace: TimeSpan.ZERO,
        },
      );
      // Another view holds the record, so the closed view keeps its answer.
      answers.onChange({ min: 1 }, vi.fn());
      await answers.retrieve({ min: 1 });
      const close = answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      close();
      members.push(rec("b", 6));
      miss();
      answers.onChange({ min: 3 }, vi.fn());
      await expect
        .poll(() => answers.getCached({ min: 3 }))
        .toEqual([rec("a", 5), rec("b", 6)]);
    });

    it("runs one more refetch round for misses during a round", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      let miss = (): void => {};
      const answers = createSpace<LimitQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: (r, q) => r.value >= q.min,
        },
        { onMissed: (callback) => ((miss = callback), () => {}) },
      );
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      const held = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await held.promise);
      miss();
      miss();
      miss();
      expect(fetch).toHaveBeenCalledTimes(2);
      held.resolve(["a"]);
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    describe("reconnect during the first fetch", () => {
      const setup = () => {
        const table = newTable();
        const fetches: Array<PromiseWithResolvers<string[]>> = [];
        let bump = (_: number): void => {};
        const answers = createSpace<LimitQ, Rec[], string, Rec>(
          {
            name: "things",
            table,
            fetch: async () => {
              const fetched = Promise.withResolvers<string[]>();
              fetches.push(fetched);
              return await fetched.promise;
            },
            compose: (records) => records,
            matches: (r, q) => r.value >= q.min,
          },
          { onEpoch: (callback) => ((bump = callback), () => {}) },
        );
        const handler = vi.fn();
        answers.onChange({ min: 3 }, handler);
        const pending = answers.retrieve({ min: 3 });
        bump(1);
        table.set("a", rec("a", 5));
        return { answers, fetches, handler, pending };
      };

      it("refetches after the first fetch settles", async () => {
        const { answers, fetches, handler, pending } = setup();
        mustAt(fetches, 0).resolve([]);
        expect(await pending).toEqual([rec("a", 5)]);
        await expect.poll(() => fetches.length).toBe(2);
        mustAt(fetches, 1).resolve(["a"]);
        await expect.poll(() => handler.mock.calls.length).toBe(2);
        expect(handler).toHaveBeenLastCalledWith([rec("a", 5)]);
        expect(answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
      });

      it("refetches after the first fetch fails", async () => {
        const { answers, fetches, handler, pending } = setup();
        mustAt(fetches, 0).reject(new Error("unreachable"));
        await expect(pending).rejects.toThrow("unreachable");
        await expect.poll(() => fetches.length).toBe(2);
        mustAt(fetches, 1).resolve(["a"]);
        await expect.poll(() => answers.getCached({ min: 3 })).toEqual([rec("a", 5)]);
        expect(handler).toHaveBeenLastCalledWith([rec("a", 5)]);
      });
    });

    it("ignores a change to a record that never matched", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5), rec("b", 4)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 2 }, vi.fn());
      await answers.retrieve({ min: 3, limit: 2 });
      table.set("z", rec("z", 1));
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("refetches wholesale when the limit is not positive", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 0 }, vi.fn());
      await answers.retrieve({ min: 3, limit: 0 });
      table.set("z", rec("z", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("refetches wholesale when another server field is set", async () => {
      const table = newTable();
      const fetch = fetchOf(table, [rec("a", 5)]);
      const answers = limitSpace(table, fetch);
      answers.onChange({ min: 3, limit: 2, searchTerm: "a" }, vi.fn());
      await answers.retrieve({ min: 3, limit: 2, searchTerm: "a" });
      table.set("z", rec("z", 1));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });
  });

  describe("server-computed queries (rule 3)", () => {
    type SearchQ = { searchTerm?: string };
    const searchSpace = (
      table: query.Table<string, Rec>,
      fetch: (query: SearchQ) => Promise<string[]>,
      hooks?: space.Hooks,
    ) =>
      createSpace<SearchQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          matches: () => true,
          serverFields: ["searchTerm"],
        },
        hooks,
      );

    // watchMemberA retrieves a search whose one member is a, and watches it.
    const watchMemberA = async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ searchTerm: "x" }, handler);
      await answers.retrieve({ searchTerm: "x" });
      handler.mockClear();
      return { table, handler };
    };

    // Regression: an optimistic write to a member entry must render before the
    // wholesale refetch lands, or the UI flashes the stale value.
    it("notifies immediately when a member entry changes", async () => {
      const { table, handler } = await watchMemberA();
      table.set("a", rec("a", 2));
      expect(handler).toHaveBeenCalledWith([rec("a", 2)]);
    });

    it("notifies immediately when a member entry is deleted", async () => {
      const { table, handler } = await watchMemberA();
      table.delete("a");
      expect(handler).toHaveBeenCalledWith([]);
    });

    it("keeps the newer of two refetches when the older lands first", async () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2), rec("c", 3)]);
      const fetch = vi.fn(async () => ["a"]);
      let bump!: (epoch: number) => void;
      const answers = searchSpace(table, fetch, {
        onEpoch: (callback) => ((bump = callback), () => {}),
      });
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      const older = Promise.withResolvers<string[]>();
      const newer = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await older.promise)
        .mockImplementationOnce(async () => await newer.promise);
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      bump(2);
      expect(fetch).toHaveBeenCalledTimes(3);
      older.resolve(["b"]);
      await scheduler.nextTask();
      expect(answers.getCached({ searchTerm: "x" })).toEqual([rec("a", 1)]);
      newer.resolve(["c"]);
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("c", 3)]);
    });

    it("refetches once more after a failed refetch that a change raced", async () => {
      const table = newTable();
      table.set([rec("a", 1)]);
      const fetch = vi.fn(async (): Promise<string[]> => {
        throw new Error("unavailable");
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await expect(answers.retrieve({ searchTerm: "x" })).rejects.toThrow(
        "unavailable",
      );
      const failed = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await failed.promise)
        .mockImplementationOnce(async () => ["a"]);
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.set("z", rec("z", 10));
      failed.reject(new Error("unavailable"));
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("a", 1)]);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("refetches after a read supersedes a refetch in flight", async () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      const fetch = vi.fn(async () => ["a"]);
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      // A failed refetch marks the answer stale, so the next read fetches.
      fetch.mockImplementationOnce(async () => {
        throw new Error("unavailable");
      });
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      const inFlight = Promise.withResolvers<string[]>();
      const read = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await inFlight.promise)
        .mockImplementationOnce(async () => await read.promise)
        .mockImplementationOnce(async () => ["b"]);
      table.set("z", rec("z", 10));
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      const reading = answers.retrieve({ searchTerm: "x" });
      expect(fetch).toHaveBeenCalledTimes(4);
      table.set("z", rec("z", 11));
      read.resolve(["a"]);
      expect(await reading).toEqual([rec("a", 1)]);
      inFlight.resolve(["a"]);
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("b", 2)]);
    });

    it("refetches once more after a refetch that a change raced", async () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2), rec("c", 3)]);
      const fetch = vi.fn(async () => ["a"]);
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      const older = Promise.withResolvers<string[]>();
      const newer = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await older.promise)
        .mockImplementationOnce(async () => await newer.promise);
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.set("z", rec("z", 10));
      // Past the refetch debounce: a second refetch in flight would have started.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(2);
      older.resolve(["b"]);
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("b", 2)]);
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      newer.resolve(["c"]);
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("c", 3)]);
    });

    it("does not notify for a change to a non-member entry", async () => {
      const { table, handler } = await watchMemberA();
      table.set("z", rec("z", 9));
      expect(handler).not.toHaveBeenCalled();
    });

    it("refetches an empty search term on a new record", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "" }, vi.fn());
      await answers.retrieve({ searchTerm: "" });
      table.set("z", rec("z", 9));
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("refetches wholesale after a debounced table change", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ searchTerm: "x" }, handler);
      await answers.retrieve({ searchTerm: "x" });
      expect(fetch).toHaveBeenCalledTimes(1);
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("refetches wholesale when serverComputed holds", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = createSpace<{ regex?: string }, Rec[], string, Rec>({
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        matches: () => true,
        serverComputed: (q) => q.regex != null,
      });
      answers.onChange({ regex: "^a" }, vi.fn());
      await answers.retrieve({ regex: "^a" });
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    // Regression: only the server recomputes membership, so a change that lands
    // while nothing subscribes reaches the answer through nothing else. Serving
    // the pre-gap answer strands it permanently.
    it("refetches an answer that settled before an unmaintained gap", async () => {
      const table = newTable();
      let members: string[] = [];
      const fetch = vi.fn(async () => {
        for (const key of members) table.set(key, rec(key, 1));
        return [...members];
      });
      const answers = searchSpace(table, fetch, { teardownGrace: TimeSpan.ZERO });
      const unsubscribe = answers.onChange({ searchTerm: "x" }, vi.fn());
      expect(await answers.retrieve({ searchTerm: "x" })).toEqual([]);
      unsubscribe();
      members = ["a"];
      table.set("a", rec("a", 1));
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("a", 1)]);
    });

    // Regression: a refetch started during the first fetch resolves into a state
    // its result no longer matches and is dropped, and nothing schedules another,
    // so the change that asked for it never reaches the answer.
    it("defers a refetch requested during the first fetch", async () => {
      const table = newTable();
      let members: string[] = [];
      let release!: () => void;
      const fetch = vi.fn(async () => {
        const snapshot = [...members];
        if (fetch.mock.calls.length === 1)
          await new Promise<void>((resolve) => (release = resolve));
        for (const key of snapshot) table.set(key, rec(key, 1));
        return snapshot;
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      const pending = answers.retrieve({ searchTerm: "x" });
      members = ["a"];
      table.set("z", rec("z", 9));
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
      release();
      await pending;
      await expect
        .poll(() => answers.getCached({ searchTerm: "x" }))
        .toEqual([rec("a", 1)]);
    });

    it("does not refetch when a subscriber arrives after the fetch", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => []);
      const answers = searchSpace(table, fetch);
      await answers.retrieve({ searchTerm: "x" });
      expect(fetch).toHaveBeenCalledTimes(1);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("keeps a settled answer when a refetch fails", async () => {
      const table = newTable();
      let reachable = true;
      const fetch = vi.fn(async () => {
        if (!reachable) throw new Error("unreachable");
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      reachable = false;
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(answers.getCached({ searchTerm: "x" })).toEqual([rec("a", 1)]);
    });

    it("fetches once when its own fetch finds new records", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.ingest(rec("a", 1));
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("does not refetch when another fetch finds new records", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => ["a"]);
      table.set("a", rec("a", 1));
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      table.ingest([rec("b", 2), rec("c", 3)]);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("refetches when the stream sets a record another fetch found", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => ["a"]);
      table.set("a", rec("a", 1));
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      table.ingest(rec("b", 2));
      table.mirrorSet("b", rec("b", 2));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("coalesces rapid table changes into a single refetch", async () => {
      const table = newTable();
      const fetch = vi.fn(async () => {
        table.set([rec("a", 1)]);
        return ["a"];
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      table.set("z1", rec("z1", 1));
      table.set("z2", rec("z2", 2));
      table.set("z3", rec("z3", 3));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("refetches within one debounce of a change while changes keep coming", async () => {
      const table = newTable();
      table.set("a", rec("a", 1));
      let members = ["a"];
      const fetch = vi.fn(async () => [...members]);
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      await answers.retrieve({ searchTerm: "x" });
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const debounces = 5;
      const gap = space.DEFAULT_DEBOUNCE.milliseconds / 2;
      for (let i = 0; i < debounces * 2; i++) {
        members = [`z${i}`];
        table.set(`z${i}`, rec(`z${i}`, i));
        await vi.advanceTimersByTimeAsync(gap);
      }
      expect(fetch).toHaveBeenCalledTimes(1 + debounces);
      const last = debounces * 2 - 1;
      expect(answers.getCached({ searchTerm: "x" })).toEqual([rec(`z${last}`, last)]);
    });

    it("publishes a refetch slower than the gap between changes", async () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const table = newTable();
      let members: string[] = [];
      const fetch = vi.fn(async () => {
        const snapshot = [...members];
        await new Promise((resolve) => setTimeout(resolve, 250));
        return snapshot;
      });
      const answers = searchSpace(table, fetch);
      answers.onChange({ searchTerm: "x" }, vi.fn());
      const first = answers.retrieve({ searchTerm: "x" });
      await vi.advanceTimersByTimeAsync(250);
      expect(await first).toEqual([]);
      members = ["a"];
      for (let i = 0; i < 20; i++) {
        table.set(`z${i}`, rec(`z${i}`, i));
        if (i === 0) table.set("a", rec("a", 1));
        await vi.advanceTimersByTimeAsync(space.DEFAULT_DEBOUNCE.milliseconds / 2);
      }
      expect(answers.getCached({ searchTerm: "x" })).toEqual([rec("a", 1)]);
    });
  });

  describe("one refetch in flight per server-computed answer", () => {
    const q: SearchQ = { searchTerm: "x" };
    const debounce = space.DEFAULT_DEBOUNCE.milliseconds;

    /** Retrieves q from a new space with a listener, then fakes timers. */
    const retrieveListened = async (hooks?: space.Hooks) => {
      const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2), rec("c", 3)]);
      const answers = searchSpace(table, fetch, { onError: () => {}, ...hooks });
      answers.onChange(q, vi.fn());
      await answers.retrieve(q);
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      return { fetch, table, answers };
    };

    /** Starts a refetch of q whose answer waits until the returned promise resolves. */
    const holdRefetch = async ({
      fetch,
      table,
    }: Awaited<ReturnType<typeof retrieveListened>>) => {
      const held = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await held.promise);
      table.set("z", rec("z", 9));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(2);
      return held;
    };

    it("should fetch nothing after a close during a refetch that a change raced", async () => {
      const spc = await retrieveListened();
      const { fetch, table, answers } = spc;
      const held = await holdRefetch(spc);
      table.set("z", rec("z", 10));
      answers.close();
      held.resolve(["b"]);
      await vi.advanceTimersByTimeAsync(0);
      expect(vi.getTimerCount()).toBe(0);
      await vi.advanceTimersByTimeAsync(10 * debounce);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should fetch nothing after a close during a refetch", async () => {
      const spc = await retrieveListened();
      const { fetch, answers } = spc;
      const held = await holdRefetch(spc);
      answers.close();
      held.resolve(["b"]);
      await vi.advanceTimersByTimeAsync(0);
      expect(vi.getTimerCount()).toBe(0);
      await vi.advanceTimersByTimeAsync(10 * debounce);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should refetch a change after a reset while the replaced refetch is in flight", async () => {
      const spc = await retrieveListened();
      const { fetch, table, answers } = spc;
      const held = await holdRefetch(spc);
      answers.reset();
      fetch.mockImplementationOnce(async () => ["c"]);
      table.set("z", rec("z", 10));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(answers.getCached(q)).toEqual([rec("c", 3)]);
      held.resolve(["b"]);
      await vi.advanceTimersByTimeAsync(0);
      expect(answers.getCached(q)).toEqual([rec("c", 3)]);
    });

    it("should refetch once more after a failed refetch of a ready answer that a change raced", async () => {
      const { fetch, table, answers } = await retrieveListened();
      const failed = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await failed.promise)
        .mockImplementationOnce(async () => ["b"]);
      table.set("z", rec("z", 9));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(2);
      table.set("z", rec("z", 10));
      failed.reject(new Error("unavailable"));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(answers.getCached(q)).toEqual([rec("b", 2)]);
    });

    it("should publish the newest answer when an epoch bump replaces a refetch that a change raced", async () => {
      let bump!: (epoch: number) => void;
      const { fetch, table, answers } = await retrieveListened({
        onEpoch: (callback) => ((bump = callback), () => {}),
      });
      const older = Promise.withResolvers<string[]>();
      const epoch = Promise.withResolvers<string[]>();
      fetch
        .mockImplementationOnce(async () => await older.promise)
        .mockImplementationOnce(async () => await epoch.promise)
        .mockImplementationOnce(async () => ["c"]);
      table.set("z", rec("z", 9));
      await vi.advanceTimersByTimeAsync(debounce);
      table.set("z", rec("z", 10));
      bump(2);
      expect(fetch).toHaveBeenCalledTimes(3);
      epoch.resolve(["b"]);
      await vi.advanceTimersByTimeAsync(0);
      expect(answers.getCached(q)).toEqual([rec("b", 2)]);
      older.resolve(["a"]);
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(4);
      expect(answers.getCached(q)).toEqual([rec("c", 3)]);
    });
  });

  describe("watches", () => {
    interface Rel extends record.Keyed<string> {
      key: string;
    }

    it("notifies a server-computed answer of a content-only change without a fetch", async () => {
      const primary = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
      });
      const foreign = new query.Table<string, Rel>({
        name: "documents",
        onError: () => {},
      });
      primary.set("a", rec("a", 1));
      const fetch = vi.fn(async () => ["a"]);
      const answers = createSpace<{ tag: string }, Rec[], string, Rec>({
        name: "things",
        table: primary,
        fetch,
        compose: (records) => records,
        triggers: [
          query.trigger(foreign, (event) => [event.key], { contentOnly: true }),
        ],
      });
      const handler = vi.fn();
      answers.onChange({ tag: "t" }, handler);
      await answers.retrieve({ tag: "t" });
      handler.mockClear();
      foreign.set("a", { key: "a" });
      expect(handler).toHaveBeenCalled();
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("rechecks and backfills keys surfaced by a foreign-table projection", async () => {
      const primary = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
        fetch: async (keys) => keys.map((k) => rec(k, 10)),
      });
      const foreign = new query.Table<string, Rel>({
        name: "documents",
        onError: () => {},
      });
      foreign.set("a", { key: "a" });
      const answers = createSpace<{ tag: string }, Rec[], string, Rec>({
        name: "things",
        table: primary,
        fetch: async () => {
          primary.set("a", rec("a", 1));
          return ["a"];
        },
        compose: (records) => records,
        matches: (r) => foreign.has(r.key),
        triggers: [query.trigger(foreign, (event) => [event.key])],
      });
      const handler = vi.fn();
      answers.onChange({ tag: "t" }, handler);
      await answers.retrieve({ tag: "t" });
      foreign.set("b", { key: "b" });
      await expect
        .poll(() => {
          const cached = answers.getCached({ tag: "t" });
          return cached != null && !query.Deleted.matches(cached) ? cached : [];
        })
        .toEqual([rec("a", 1), rec("b", 10)]);
      foreign.delete("a");
      await expect
        .poll(() => {
          const cached = answers.getCached({ tag: "t" });
          return cached != null && !query.Deleted.matches(cached) ? cached : [];
        })
        .toEqual([rec("b", 10)]);
    });

    it.each([
      {
        failure: "deletion",
        error: new NotFoundError("gone"),
        reports: 0,
        records: [rec("b", 10)],
      },
      {
        failure: "access denial",
        error: new AccessDeniedError("gone"),
        reports: 1,
        records: [rec("b", 10)],
      },
      {
        failure: "transport error",
        error: new Error("unreachable"),
        reports: 2,
        records: [],
      },
    ])("handles $failure during backfill", async ({ error, reports, records }) => {
      const primary = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
        fetch: async (keys) => {
          if (keys.includes("gone")) throw error;
          return keys.map((k) => rec(k, 10));
        },
      });
      const foreign = new query.Table<string, Rel>({
        name: "documents",
        onError: () => {},
      });
      const onError = vi.fn();
      const answers = createSpace<{ tag: string }, Rec[], string, Rec>(
        {
          name: "things",
          table: primary,
          fetch: async () => [],
          compose: (records) => records,
          matches: (r) => foreign.has(r.key),
          triggers: [query.trigger(foreign, (event) => [event.key, "gone"])],
        },
        { onError },
      );
      answers.onChange({ tag: "t" }, vi.fn());
      await answers.retrieve({ tag: "t" });
      foreign.set("b", { key: "b" });
      await expect
        .poll(() => {
          const cached = answers.getCached({ tag: "t" });
          return cached != null && !query.Deleted.matches(cached) ? cached : [];
        })
        .toEqual(records);
      await expect.poll(() => onError.mock.calls.length).toBe(reports);
      if (reports > 0)
        expect(onError).toHaveBeenCalledWith(expect.objectContaining({ cause: error }));
    });

    it("schedules a wholesale refetch when a watch projects refetch", async () => {
      const table = newTable();
      const foreign = new query.Table<string, Rel>({
        name: "documents",
        onError: () => {},
      });
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = createSpace<Q, number, string, Rec>({
        name: "thing",
        table,
        fetch,
        compose: (records) => records[0]?.value ?? 0,
        keyOf: (query) => query.k,
        triggers: [query.trigger(foreign, () => "refetch")],
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      foreign.set("x", { key: "x" });
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });
  });

  describe("close", () => {
    it("notifies no subscriber of a first fetch that ends after a close", async () => {
      const table = newTable();
      table.set([rec("a", 1)]);
      const inFlight = Promise.withResolvers<string[]>();
      const answers = searchSpace(table, async () => await inFlight.promise);
      const handler = vi.fn();
      answers.onChange({ searchTerm: "x" }, handler);
      const first = answers.retrieve({ searchTerm: "x" });
      answers.close();
      inFlight.resolve(["a"]);
      expect(await first).toEqual([rec("a", 1)]);
      await scheduler.nextTask();
      expect(handler).not.toHaveBeenCalled();
    });

    it("notifies no subscriber of a refetch that ends after a close", async () => {
      const table = newTable();
      table.set([rec("a", 1), rec("b", 2)]);
      const fetch = vi.fn(async () => ["a"]);
      const answers = searchSpace(table, fetch);
      const handler = vi.fn();
      answers.onChange({ searchTerm: "x" }, handler);
      await answers.retrieve({ searchTerm: "x" });
      const inFlight = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await inFlight.promise);
      table.set("z", rec("z", 9));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      handler.mockClear();
      answers.close();
      inFlight.resolve(["b"]);
      await scheduler.nextTask();
      expect(handler).not.toHaveBeenCalled();
    });

    it("fetches nothing after a close for a change that a refetch in flight replays", async () => {
      const table = newTable();
      table.set([rec("a", 5)]);
      const fetch = vi.fn(async () => ["a"]);
      let bump!: (epoch: number) => void;
      const answers = createSpace<{ min: number }, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          // A negative value is one that the client cannot decide.
          matches: (r, q) => (r.value < 0 ? null : r.value >= q.min),
        },
        { onEpoch: (callback) => ((bump = callback), () => {}) },
      );
      answers.onChange({ min: 3 }, vi.fn());
      await answers.retrieve({ min: 3 });
      const inFlight = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await inFlight.promise);
      bump(2);
      expect(fetch).toHaveBeenCalledTimes(2);
      table.set("u", rec("u", -1));
      answers.close();
      inFlight.resolve(["a"]);
      // Past the refetch debounce: a refetch that the replay asked for would have run.
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("notifies no subscriber that joins after a close", async () => {
      const table = newTable();
      table.set([rec("a", 1)]);
      const fetch = vi.fn(async () => ["a"]);
      const answers = searchSpace(table, fetch);
      answers.close();
      const handler = vi.fn();
      answers.onChange({ searchTerm: "x" }, handler);
      expect(await answers.retrieve({ searchTerm: "x" })).toEqual([rec("a", 1)]);
      table.set("a", rec("a", 2));
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(handler).not.toHaveBeenCalled();
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("sets no timer when a subscriber leaves after a close", () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const answers = searchSpace(newTable(), async () => []);
      const release = answers.onChange({ searchTerm: "x" }, vi.fn());
      answers.close();
      release();
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  describe("epochs", () => {
    it("refetches maintained answers on an epoch bump", async () => {
      const table = newTable();
      let bump: (epoch: number) => void = () => {};
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = singleSpace(table, fetch, {
        onEpoch: (callback: (epoch: number) => void) => {
          bump = callback;
          return () => {};
        },
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      bump(2);
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    it("does not refetch unmaintained answers on an epoch bump", async () => {
      const table = newTable();
      let bump: (epoch: number) => void = () => {};
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = singleSpace(table, fetch, {
        onEpoch: (callback: (epoch: number) => void) => {
          bump = callback;
          return () => {};
        },
      });
      await answers.retrieve(qA);
      bump(2);
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("does not refetch maintained answers when the epoch returns to 0", async () => {
      const table = newTable();
      let bump: (epoch: number) => void = () => {};
      const fetch = vi.fn(async () => {
        table.set("a", rec("a", 1));
        return ["a"];
      });
      const answers = singleSpace(table, fetch, {
        onEpoch: (callback: (epoch: number) => void) => {
          bump = callback;
          return () => {};
        },
      });
      answers.onChange(qA, vi.fn());
      await answers.retrieve(qA);
      bump(0);
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(fetch).toHaveBeenCalledTimes(1);
    });
  });

  describe("identity-gated settle", () => {
    it("ignores a late resolution that follows a maintenance update", async () => {
      const table = newTable();
      let resolve: (keys: string[]) => void = () => {};
      const answers = singleSpace(
        table,
        () =>
          new Promise<string[]>((r) => {
            resolve = r;
          }),
      );
      answers.onChange(qA, vi.fn());
      const promise = answers.retrieve(qA);
      table.set("a", rec("a", 99));
      resolve(["a"]);
      await promise;
      expect(answers.getCached(qA)).toEqual(99);
    });
  });
});

describe("referential stability", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (key: string, name: string): Doc => ({ key, name });
  const newDocTable = () =>
    new query.Table<string, Doc>({ name: "documents", onError: () => {} });
  /** Identity-compose single space: the answer is the table entry itself. */
  const identitySpace = (
    table: query.Table<string, Doc>,
    fetch: (query: Q) => Promise<string[]>,
  ) =>
    createSpace<Q, Doc, string, Doc>({
      name: "doc",
      table,
      fetch,
      compose: (records) => mustAt(records, 0),
      keyOf: (query) => query.k,
      single: true,
    });

  /** Query-dependent compose: the answer is assembled per read, as the device status
   *  and rack status composes are. */
  const composingSpace = (
    table: query.Table<string, Doc>,
    suffix: () => string,
    fetch: (query: Q) => Promise<string[]> = async () => ["a"],
  ) =>
    createSpace<Q, Doc, string, Doc>({
      name: "doc",
      table,
      fetch,
      compose: (records) => ({
        ...mustAt(records, 0),
        name: `${mustAt(records, 0).name}${suffix()}`,
      }),
      keyOf: (query) => query.k,
      single: true,
    });

  it("returns the table entry itself for identity composes", () => {
    const table = newDocTable();
    const entry = doc("a", "one");
    table.set("a", entry);
    const answers = identitySpace(table, async () => ["a"]);
    expect(answers.getCached(qA)).toBe(entry);
  });

  it("returns the same reference across query-less reads of an allocating compose", () => {
    const table = newDocTable();
    table.set("a", doc("a", "one"));
    const answers = composingSpace(table, () => "");
    expect(answers.getCached(qA)).toBe(answers.getCached(qA));
  });

  it("returns a new reference from an allocating compose only after the entry changes", () => {
    const table = newDocTable();
    table.set("a", doc("a", "one"));
    const answers = composingSpace(table, () => "");
    const first = answers.getCached(qA);
    table.set("a", doc("a", "two"));
    const second = answers.getCached(qA);
    expect(second).not.toBe(first);
    expect(query.isLive(second) ? second.name : null).toEqual("two");
  });

  it("holds a query-less answer when an input outside the table changes", () => {
    const table = newDocTable();
    table.set("a", doc("a", "one"));
    let suffix = "";
    const answers = composingSpace(table, () => suffix);
    expect(query.isLive(answers.getCached(qA))).toBe(true);
    suffix = "-aliased";
    const next = answers.getCached(qA);
    expect(query.isLive(next) ? next.name : null).toEqual("one");
  });

  it("recomposes a subscribed answer when a watched foreign table changes", async () => {
    const table = newDocTable();
    const foreign = new query.Table<string, Doc>({
      name: "documents",
      onError: () => {},
    });
    let suffix = "";
    const answers = createSpace<Q, Doc, string, Doc>({
      name: "doc",
      table,
      fetch: async () => {
        table.set("a", doc("a", "one"));
        return ["a"];
      },
      compose: (records) => ({
        ...mustAt(records, 0),
        name: `${mustAt(records, 0).name}${suffix}`,
      }),
      keyOf: (query) => query.k,
      single: true,
      triggers: [query.trigger(foreign, () => ["a"])],
    });
    const off = answers.onChange(qA, vi.fn());
    try {
      await answers.retrieve(qA);
      suffix = "-aliased";
      foreign.set("a", doc("a", "trigger"));
      await expect
        .poll(() => {
          const cached = answers.getCached(qA);
          return query.isLive(cached) ? cached.name : null;
        })
        .toEqual("one-aliased");
    } finally {
      off();
    }
  });

  it("returns the same reference across repeated query-less reads", () => {
    const table = newDocTable();
    table.set("a", doc("a", "one"));
    const answers = identitySpace(table, async () => ["a"]);
    expect(answers.getCached(qA)).toBe(answers.getCached(qA));
  });

  it("returns a new entry reference only after the entry changes", async () => {
    const table = newDocTable();
    const first = doc("a", "one");
    const answers = identitySpace(table, async () => {
      table.set("a", first);
      return ["a"];
    });
    answers.onChange(qA, vi.fn());
    await answers.retrieve(qA);
    expect(answers.getCached(qA)).toBe(first);
    const second = doc("a", "two");
    table.set("a", second);
    expect(answers.getCached(qA)).toBe(second);
  });

  it("returns the same Deleted instance across repeated reads", () => {
    const table = newDocTable();
    const entry = doc("a", "one");
    table.set("a", entry);
    table.delete("a");
    const answers = identitySpace(table, async () => ["a"]);
    const first = expectDeleted(answers.getCached(qA));
    expect(answers.getCached(qA)).toBe(first);
    expect(first.corpse).toBe(entry);
  });

  it("interns composed corpses so non-identity deleted answers are stable", () => {
    const table = newTable();
    table.set("a", rec("a", 9));
    table.delete("a");
    const answers = singleSpace(table, async () => ["a"]);
    const first = expectDeleted(answers.getCached(qA));
    expect(answers.getCached(qA)).toBe(first);
    expect(first.corpse).toEqual(9);
  });

  it("delivers bare entries and interned Deleted instances through onChange", async () => {
    const table = newDocTable();
    const answers = identitySpace(table, async () => {
      table.set("a", doc("a", "one"));
      return ["a"];
    });
    const handler = vi.fn();
    answers.onChange(qA, handler);
    await answers.retrieve(qA);
    const next = doc("a", "two");
    table.set("a", next);
    expect(handler.mock.lastCall?.[0]).toBe(next);
    table.delete("a");
    expect(handler.mock.lastCall?.[0]).toBe(answers.getCached(qA));
    expect(expectDeleted(handler.mock.lastCall?.[0]).corpse).toBe(next);
  });

  it("brands deleted answers so matches rejects live data", () => {
    const table = newDocTable();
    const entry = doc("a", "one");
    table.set("a", entry);
    const answers = identitySpace(table, async () => ["a"]);
    expect(query.Deleted.matches(answers.getCached(qA))).toBe(false);
    table.delete("a");
    expect(query.Deleted.matches(answers.getCached(qA))).toBe(true);
  });
});

describe("failed refetch", () => {
  interface Rec extends record.Keyed<string> {
    key: string;
    value: number;
  }
  type SearchQ = { searchTerm: string };
  const rec = (key: string, value: number): Rec => ({ key, value });
  const q: SearchQ = { searchTerm: "x" };
  const debounce = space.DEFAULT_DEBOUNCE.milliseconds;
  // The waits of the three retries, and the debounce before the first refetch.
  const retryWaits = TimeSpan.seconds(1 + 2 + 4 + 1).milliseconds;

  const setup = async () => {
    const onError = (_: Error): void => {};
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const table = new query.Table<string, Rec>({ name: "documents", onError });
    table.set([rec("a", 1), rec("b", 2)]);
    const answers = createSpace<SearchQ, Rec[], string, Rec>(
      {
        name: "things",
        table,
        fetch,
        compose: (records) => records,
        serverFields: ["searchTerm"],
      },
      { teardownGrace: TimeSpan.seconds(5), onError },
    );
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    return { table, answers, fetch };
  };

  it("should retry a failed refetch until it succeeds", async () => {
    const { table, answers, fetch } = await setup();
    fetch
      .mockRejectedValueOnce(new Error("internal"))
      .mockRejectedValueOnce(new Error("internal"))
      .mockResolvedValueOnce(["b"]);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(retryWaits);
    expect(fetch).toHaveBeenCalledTimes(4);
    expect(answers.getCached(q)).toEqual([rec("b", 2)]);
  });

  it("should fetch on the next read once the retries run out", async () => {
    const { table, answers, fetch } = await setup();
    for (let i = 0; i < 4; i++) fetch.mockRejectedValueOnce(new Error("internal"));
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(retryWaits);
    expect(fetch).toHaveBeenCalledTimes(5);
    expect(answers.getCached(q)).toEqual([rec("a", 1)]);
    await vi.advanceTimersByTimeAsync(retryWaits);
    expect(fetch).toHaveBeenCalledTimes(5);
    await answers.retrieve(q);
    expect(fetch).toHaveBeenCalledTimes(6);
  });

  it("should refetch after the debounce when a change lands during a retry wait", async () => {
    const { table, answers, fetch } = await setup();
    fetch.mockRejectedValueOnce(new Error("internal")).mockResolvedValueOnce(["b"]);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
    table.set("z", rec("z", 10));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(answers.getCached(q)).toEqual([rec("b", 2)]);
  });

  it("should not retry a refetch that the Core could not answer", async () => {
    const { table, fetch } = await setup();
    fetch.mockRejectedValue(new Unreachable());
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(retryWaits);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("should not retry after the space closes", async () => {
    const { table, answers, fetch } = await setup();
    fetch.mockRejectedValue(new Error("internal"));
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    answers.close();
    await vi.advanceTimersByTimeAsync(retryWaits);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  describe("report", () => {
    // A trigger that does not cover the answer, so a failed refetch is reported.
    const setupReported = async () => {
      const onError = vi.fn();
      const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
      const table = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
      });
      table.set([rec("a", 1), rec("b", 2)]);
      const answers = createSpace<SearchQ, Rec[], string, Rec>(
        {
          name: "things",
          table,
          fetch,
          compose: (records) => records,
          serverFields: ["searchTerm"],
          triggers: [{ attach: () => () => {}, version: () => 0, covers: () => false }],
        },
        { teardownGrace: TimeSpan.seconds(5), onError },
      );
      answers.onChange(q, vi.fn());
      await answers.retrieve(q);
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      fetch.mockRejectedValue(new Error("internal"));
      return { table, fetch, onError };
    };

    it("should report once, only after the last retry fails", async () => {
      const { table, fetch, onError } = await setupReported();
      table.set("z", rec("z", 9));
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1 + 2 + 1).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(4);
      expect(onError).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(4).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(5);
      expect(onError).toHaveBeenCalledOnce();
    });

    it("should count the refetch that a change deferred as the next retry", async () => {
      const { table, fetch, onError } = await setupReported();
      const held = Promise.withResolvers<string[]>();
      fetch.mockImplementationOnce(async () => await held.promise);
      table.set("z", rec("z", 9));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(2);
      table.set("z", rec("z", 10));
      held.reject(new Error("internal"));
      await vi.advanceTimersByTimeAsync(debounce);
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(onError).not.toHaveBeenCalled();
    });

    it("should keep the retry count when changes land during the retries", async () => {
      const { table, onError } = await setupReported();
      for (let i = 0; i < 5; i++) {
        table.set("z", rec("z", 10 + i));
        await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(500).milliseconds);
      }
      expect(onError).toHaveBeenCalledOnce();
    });
  });
});
