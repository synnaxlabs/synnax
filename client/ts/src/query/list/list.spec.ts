// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { assertDefined, mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { ValidationError } from "@/index";
import { query } from "@/query";
import { list } from "@/query/list";
import { space } from "@/query/space";

interface Rec {
  key: string;
  name: string;
  value: number;
}
const rec = (key: string, name: string, value = 1): Rec => ({ key, name, value });

type Order = { field: "name"; descending?: boolean };
type Cursor = { key: string; name?: string };
type Q = {
  min?: number;
  limit?: number;
  order?: Order;
  after?: Cursor;
  searchTerm?: string;
};

const cursor = (r: Rec, order?: Order): Cursor =>
  order == null ? { key: r.key } : { key: r.key, name: r.name };

const compareStrings = (a: string, b: string): number => (a < b ? -1 : a > b ? 1 : 0);

const compareCursors = (a: Cursor, b: Cursor, order?: Order): number => {
  if (order == null) return compareStrings(a.key, b.key);
  const c = compareStrings(a.name ?? "", b.name ?? "") || compareStrings(a.key, b.key);
  return order.descending === true ? -c : c;
};

const matches = (r: Rec, q: Q): boolean => r.value >= (q.min ?? 0);

/** Pages the records it holds the way the Core does. */
const createCore = (records: Rec[]) => {
  const core = { records };
  const fetch = vi.fn(async (q: Q): Promise<Rec[]> => {
    if (q.searchTerm != null)
      return core.records
        .filter((r) => r.name.includes(q.searchTerm as string))
        .slice(0, q.limit);
    const sorted = core.records
      .filter((r) => matches(r, q))
      .sort((a, b) => compareCursors(cursor(a, q.order), cursor(b, q.order), q.order));
    const { after } = q;
    const past =
      after == null
        ? sorted
        : sorted.filter((r) => compareCursors(cursor(r, q.order), after, q.order) > 0);
    return past.slice(0, q.limit);
  });
  return { core, fetch };
};

const byName: Order = { field: "name" };

const setup = (records: Rec[], hooks: space.Hooks = {}) => {
  const table = new query.Table<string, Rec>({ name: "documents", onError: () => {} });
  const { core, fetch } = createCore(records);
  const lists = new list.Lists<Q, Rec, string, Rec, Cursor, Order>(
    {
      name: "thing",
      table,
      fetch,
      compose: (r) => r,
      matches,
      cursor,
      compare: compareCursors,
    },
    { teardownGrace: TimeSpan.ZERO, ...hooks },
  );
  return { table, core, fetch, lists };
};

const names = (window?: list.Window<Rec, Cursor>) => window?.records.map((r) => r.name);

describe("Lists", () => {
  describe("retrieve", () => {
    it("should fetch the first page in order and end at its last record", async () => {
      const { lists, fetch } = setup([rec("1", "c"), rec("2", "a"), rec("3", "b")]);
      const window = await lists.list({ order: byName, limit: 2 }).retrieve();
      expect(names(window)).toEqual(["a", "b"]);
      expect(window.end).toEqual({ key: "3", name: "b" });
      expect(fetch).toHaveBeenCalledWith({ order: byName, limit: 2 }, undefined);
    });

    it("should hold the seq that the fetch answers", async () => {
      const table = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
      });
      const lists = new list.Lists<Q, Rec, string, Rec, Cursor, Order>(
        {
          name: "thing",
          table,
          fetch: async () => ({ records: [rec("1", "a"), rec("2", "b")], seq: 4 }),
          compose: (r) => r,
          matches,
          cursor,
          compare: compareCursors,
        },
        { teardownGrace: TimeSpan.ZERO },
      );
      await lists.list({ order: byName }).retrieve();
      expect([table.seqOf("1"), table.seqOf("2")]).toEqual([4, 4]);
    });

    it("should end at null when the page holds every match", async () => {
      const { lists } = setup([rec("1", "c"), rec("2", "a")]);
      const window = await lists.list({ order: byName, limit: 5 }).retrieve();
      expect(names(window)).toEqual(["a", "c"]);
      expect(window.end).toBeNull();
    });

    it("should fetch every match when the query sets no limit", async () => {
      const { lists, fetch } = setup([rec("1", "c"), rec("2", "a")]);
      const window = await lists.list({ order: byName }).retrieve();
      expect(window.end).toBeNull();
      expect(fetch).toHaveBeenCalledWith(
        { order: byName, limit: undefined },
        undefined,
      );
    });

    it("should reject a limit that is not positive", () => {
      const { lists } = setup([]);
      expect(() => lists.list({ order: byName, limit: 0 })).toThrow(
        new ValidationError("a thing list needs a positive limit"),
      );
    });

    it("should page in key order when the query sets no order", async () => {
      const { lists } = setup([rec("2", "a"), rec("1", "b"), rec("3", "c")]);
      const window = await lists.list({ limit: 2 }).retrieve();
      expect(window.records.map((r) => r.key)).toEqual(["1", "2"]);
      expect(window.end).toEqual({ key: "2" });
    });

    it("should share one window between limits of one query", async () => {
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")]);
      const small = lists.list({ order: byName, limit: 1 });
      small.onChange(vi.fn());
      await small.retrieve();
      const window = await lists.list({ order: byName, limit: 3 }).retrieve();
      expect(names(window)).toEqual(["a", "b", "c"]);
      expect(fetch).toHaveBeenLastCalledWith(
        { order: byName, after: { key: "1", name: "a" }, limit: 2 },
        undefined,
      );
      expect(names(small.getCached())).toEqual(["a", "b", "c"]);
    });

    it("should serve a maintained window without fetching", async () => {
      const { lists, fetch } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName, limit: 1 });
      list.onChange(vi.fn());
      await list.retrieve();
      await list.retrieve();
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should apply a change between its subscribe and its first fetch", async () => {
      const { lists, table } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      list.onChange(vi.fn());
      table.set("2", rec("2", "b"));
      expect(names(await list.retrieve())).toEqual(["a", "b"]);
    });

    it("should fetch again on a change before a subscribe during its first fetch", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      fetch.mockImplementationOnce(async () => {
        core.records.push(rec("2", "b"));
        table.set("2", rec("2", "b"));
        list.onChange(vi.fn());
        return [rec("1", "a")];
      });
      await list.retrieve();
      await expect.poll(() => names(list.getCached())).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should fetch again on every read of an unmaintained window", async () => {
      const { lists, fetch } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName, limit: 1 });
      await list.retrieve();
      await list.retrieve();
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should refetch the windows the predicate selects", async () => {
      const { lists, fetch } = setup([rec("a", "a")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      await list.retrieve();
      const before = fetch.mock.calls.length;
      lists.refetchMatching(() => false);
      lists.refetchMatching((q) => q.order?.field === "name");
      await expect.poll(() => fetch.mock.calls.length).toBe(before + 1);
      release();
    });

    it("should return the same list for equal queries", () => {
      const { lists } = setup([]);
      const list = lists.list({ order: byName, limit: 2 });
      expect(lists.list({ limit: 2, order: { field: "name" } })).toBe(list);
      expect(lists.list({ order: byName, limit: 3 })).not.toBe(list);
    });

    it("should return undefined from getCached while a smaller limit shortens the window", async () => {
      const { lists } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")]);
      const small = lists.list({ order: byName, limit: 1 });
      small.onChange(vi.fn());
      await small.retrieve();
      expect(names(small.getCached())).toEqual(["a"]);
      const larger = lists.list({ order: byName, limit: 2 });
      expect(larger.getCached()).toBeUndefined();
      expect(lists.list({ order: byName }).getCached()).toBeUndefined();
      expect(names(await larger.retrieve())).toEqual(["a", "b"]);
      expect(names(larger.getCached())).toEqual(["a", "b"]);
      expect(names(await lists.list({ order: byName }).retrieve())).toEqual([
        "a",
        "b",
        "c",
      ]);
      expect(names(lists.list({ order: byName }).getCached())).toEqual(["a", "b", "c"]);
    });

    it("should not deliver a short window to a reader whose fetch is in flight", async () => {
      const { lists, fetch, table } = setup([rec("2", "b"), rec("3", "c")]);
      const small = lists.list({ order: byName, limit: 1 });
      small.onChange(vi.fn());
      await small.retrieve();
      const all = lists.list({ order: byName });
      const handler = vi.fn();
      all.onChange(handler);
      const page = Promise.withResolvers<Rec[]>();
      fetch.mockImplementationOnce(async () => await page.promise);
      const read = all.retrieve();
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.set("1", rec("1", "a"));
      expect(names(small.getCached())).toEqual(["a", "b"]);
      expect(handler).not.toHaveBeenCalled();
      page.resolve([rec("1", "a"), rec("2", "b"), rec("3", "c")]);
      expect(names(await read)).toEqual(["a", "b", "c"]);
      expect(names(handler.mock.lastCall?.[0])).toEqual(["a", "b", "c"]);
    });

    it("should return undefined from getCached before a fetch", () => {
      const { lists } = setup([rec("1", "a")]);
      expect(lists.list({ order: byName }).getCached()).toBeUndefined();
    });
  });

  describe("matches", () => {
    it("should match a cached record against the query with no fetch", () => {
      const { lists, table, fetch } = setup([]);
      table.set("1", rec("1", "a", 2));
      table.set("2", rec("2", "b", 0));
      const list = lists.list({ min: 1 });
      expect(list.matches("1")).toBe(true);
      expect(list.matches("2")).toBe(false);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should return null for a key that the cache does not hold", () => {
      const { lists } = setup([rec("1", "a")]);
      expect(lists.list({ min: 1 }).matches("1")).toBeNull();
    });

    it("should return null for a search, which only the Core can match", () => {
      const { lists, table } = setup([]);
      table.set("1", rec("1", "a"));
      expect(lists.list({ searchTerm: "a" }).matches("1")).toBeNull();
    });
  });

  describe("more", () => {
    it("should fetch past the end and add the page", async () => {
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")]);
      const list = lists.list({ order: byName, limit: 2 });
      list.onChange(vi.fn());
      await list.retrieve();
      const window = await list.more(2);
      expect(names(window)).toEqual(["a", "b", "c"]);
      expect(window.end).toBeNull();
      expect(fetch).toHaveBeenLastCalledWith(
        { order: byName, after: { key: "2", name: "b" }, limit: 2 },
        undefined,
      );
    });

    it("should fetch nothing when the window holds every match", async () => {
      const { lists, fetch } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName, limit: 2 });
      list.onChange(vi.fn());
      await list.retrieve();
      await list.more(2);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should fetch an unmaintained window again from its start", async () => {
      const { lists, core, table, fetch } = setup([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "c"),
        rec("4", "d"),
      ]);
      const list = lists.list({ order: byName, limit: 3 });
      await list.retrieve();
      core.records = core.records.filter(({ key }) => key !== "2");
      table.delete("2");
      expect(names(await list.more(1))).toEqual(["a", "c", "d"]);
      expect(fetch).toHaveBeenLastCalledWith({ order: byName, limit: 4 }, undefined);
    });

    it("should fetch nothing for a count that is not positive", async () => {
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName, limit: 1 });
      list.onChange(vi.fn());
      await list.retrieve();
      expect(names(await list.more(0))).toEqual(["a"]);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should keep ties at the page edge", async () => {
      const { lists } = setup([rec("1", "a"), rec("2", "a"), rec("3", "a")]);
      const list = lists.list({ order: byName, limit: 2 });
      await list.retrieve();
      const window = await list.more(2);
      expect(window.records.map((r) => r.key)).toEqual(["1", "2", "3"]);
    });

    it("should apply a change that raced the page", async () => {
      const { lists, table, fetch } = setup([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "d"),
      ]);
      const list = lists.list({ order: byName, limit: 2 });
      list.onChange(vi.fn());
      await list.retrieve();
      const page = Promise.withResolvers<Rec[]>();
      fetch.mockImplementationOnce(async () => await page.promise);
      const more = list.more(2);
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      table.set("4", rec("4", "c"));
      page.resolve([rec("3", "d")]);
      expect(names(await more)).toEqual(["a", "b", "c", "d"]);
    });
  });

  describe("changes", () => {
    const maintained = async (records: Rec[], q: Q = { order: byName, limit: 2 }) => {
      const s = setup(records);
      const handler = vi.fn();
      const list = s.lists.list(q);
      list.onChange(handler);
      await list.retrieve();
      return { ...s, list, handler };
    };

    it("should place a match that sorts before the end", async () => {
      const { table, list, handler } = await maintained([
        rec("1", "a"),
        rec("2", "c"),
        rec("3", "d"),
      ]);
      table.set("4", rec("4", "b"));
      expect(names(list.getCached())).toEqual(["a", "b", "c"]);
      expect(names(handler.mock.lastCall?.[0])).toEqual(["a", "b", "c"]);
    });

    it("should leave out a match that sorts past the end", async () => {
      const { table, list, handler } = await maintained([
        rec("1", "a"),
        rec("2", "c"),
        rec("3", "d"),
      ]);
      handler.mockClear();
      table.set("4", rec("4", "e"));
      expect(names(list.getCached())).toEqual(["a", "c"]);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should admit every match when the window ends at null", async () => {
      const { table, list } = await maintained([rec("1", "a")]);
      table.set("4", rec("4", "z"));
      expect(names(list.getCached())).toEqual(["a", "z"]);
    });

    it("should move a renamed member to its new place", async () => {
      const { table, list } = await maintained([rec("1", "a"), rec("2", "b")], {
        order: byName,
      });
      table.set("1", rec("1", "c"));
      expect(names(list.getCached())).toEqual(["b", "c"]);
    });

    it("should move a member renamed past the end out of the window", async () => {
      const { table, list } = await maintained([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "c"),
      ]);
      table.set("1", rec("1", "z"));
      expect(names(list.getCached())).toEqual(["b"]);
    });

    it("should remove a member that stops matching", async () => {
      const { table, list } = await maintained([rec("1", "a"), rec("2", "b")], {
        order: byName,
        min: 1,
      });
      table.set("1", rec("1", "a", 0));
      expect(names(list.getCached())).toEqual(["b"]);
    });

    it("should serve and deliver a paged window that a delete shortens", async () => {
      const { table, list, handler } = await maintained([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "c"),
      ]);
      table.delete("1");
      expect(names(list.getCached())).toEqual(["b"]);
      expect(names(handler.mock.lastCall?.[0])).toEqual(["b"]);
    });

    it("should remove a deleted member and keep the end", async () => {
      const { table, list } = await maintained([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "c"),
      ]);
      table.delete("2");
      const window = list.getCached();
      expect(names(window)).toEqual(["a"]);
      expect(window?.end).toEqual({ key: "2", name: "b" });
    });

    it("should fill a window that a deleted member leaves short", async () => {
      const { table, core, list, handler } = await maintained(
        [rec("1", "a"), rec("2", "b"), rec("3", "c")],
        { order: byName, limit: 1 },
      );
      core.records = core.records.filter((r) => r.key !== "1");
      table.delete("1");
      await expect.poll(() => names(list.getCached())).toEqual(["b"]);
      expect(names(handler.mock.lastCall?.[0])).toEqual(["b"]);
    });

    it("should fill a window that a member moved past the end leaves short", async () => {
      const { table, core, list } = await maintained(
        [rec("1", "a"), rec("2", "b"), rec("3", "c")],
        { order: byName, limit: 1 },
      );
      core.records[0] = rec("1", "z");
      table.set("1", rec("1", "z"));
      await expect.poll(() => names(list.getCached())).toEqual(["b"]);
    });

    it("should not fetch again when a change leaves the window full", async () => {
      const { table, core, list, fetch } = await maintained([
        rec("1", "a"),
        rec("2", "c"),
        rec("3", "d"),
      ]);
      core.records.push(rec("4", "b"));
      table.set("4", rec("4", "b"));
      expect(names(list.getCached())).toEqual(["a", "b", "c"]);
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 2));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should place several changes of one batch", async () => {
      const { table, list } = await maintained([rec("1", "b"), rec("2", "d")], {
        order: byName,
      });
      table.set([rec("1", "e"), rec("3", "a"), rec("2", "c")]);
      expect(names(list.getCached())).toEqual(["a", "c", "e"]);
    });

    it("should deliver the stream writes of one batch once", async () => {
      const records = [rec("1", "b"), rec("2", "d")];
      const { table, list, handler } = await maintained(records, { order: byName });
      handler.mockClear();
      table.batch(() => {
        table.mirrorSet("1", rec("1", "e"));
        table.mirrorSet("3", rec("3", "a"));
      });
      expect(handler).toHaveBeenCalledOnce();
      expect(names(list.getCached())).toEqual(["a", "d", "e"]);
    });

    it("should place a member that a batch moves after it deletes another", async () => {
      const records = [rec("1", "a"), rec("2", "b")];
      const { table, list, handler } = await maintained(records, { order: byName });
      handler.mockClear();
      table.batch(() => {
        table.mirrorDelete(["1"]);
        table.mirrorSet("2", rec("2", "c"));
      });
      expect(handler).toHaveBeenCalledOnce();
      expect(names(list.getCached())).toEqual(["c"]);
    });

    it("should order a descending list from its largest value", async () => {
      const { table, list } = await maintained([rec("1", "a"), rec("2", "c")], {
        order: { field: "name", descending: true },
      });
      table.set("3", rec("3", "b"));
      expect(names(list.getCached())).toEqual(["c", "b", "a"]);
    });

    it("should place again a written key that a refetch left out", async () => {
      const { table, lists, list, fetch, core } = await maintained([rec("1", "a")], {
        order: byName,
      });
      table.set("2", rec("2", "b"));
      lists.refetchMatching(() => true);
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await expect.poll(() => names(list.getCached())).toEqual(["a"]);
      core.records.push(rec("2", "b"));
      table.set("2", rec("2", "b"));
      expect(names(list.getCached())).toEqual(["a", "b"]);
    });
  });

  describe("local edits", () => {
    /**
     * Puts the record in the table as its base and shows the value on top of it until
     * the Core applies the edit, as the action controller does.
     */
    const showEdit = (table: query.Table<string, Rec>, base: Rec, value: number) => {
      const bases = new Map<string, Rec>();
      table.intercept({
        base: (key) => bases.get(key),
        apply: (key, next) => {
          if (key !== base.key) return next;
          bases.set(key, next);
          return { ...next, value };
        },
        keys: () => bases.keys(),
      });
      table.set(base.key, base);
    };

    it("should place a record by its local edit when the Core answers without the edit", async () => {
      const { table, lists } = setup([rec("1", "a", 0), rec("2", "b")]);
      // Shows key 1 as matching until the Core applies its edit, as the action
      // controller does.
      const bases = new Map<string, Rec>();
      table.intercept({
        base: (key) => bases.get(key),
        apply: (key, value) => {
          if (key !== "1") return value;
          bases.set(key, value);
          return { ...value, value: 1 };
        },
        keys: () => bases.keys(),
      });
      table.set("1", rec("1", "a", 0));
      const window = await lists.list({ min: 1, order: byName, limit: 5 }).retrieve();
      expect(names(window)).toEqual(["a", "b"]);
    });

    it("should place on more a record that an unsent edit makes match", async () => {
      const base = rec("3", "c", 0);
      const { lists, table } = setup([
        rec("1", "a"),
        rec("2", "b"),
        base,
        rec("4", "d"),
      ]);
      showEdit(table, base, 1);
      const list = lists.list({ order: byName, min: 1, limit: 2 });
      list.onChange(vi.fn());
      expect(names(await list.retrieve())).toEqual(["a", "b"]);
      expect(names(await list.more(2))).toEqual(["a", "b", "c", "d"]);
    });

    it("should leave out on more a record an unsent edit stops matching", async () => {
      const base = rec("3", "c");
      const { lists, table } = setup([
        rec("1", "a"),
        rec("2", "b"),
        base,
        rec("4", "d"),
      ]);
      showEdit(table, base, 0);
      const list = lists.list({ order: byName, min: 1, limit: 2 });
      list.onChange(vi.fn());
      expect(names(await list.retrieve())).toEqual(["a", "b"]);
      expect(names(await list.more(2))).toEqual(["a", "b", "d"]);
    });
  });

  it("should place an edited key whose edit the Core applies while a page is in flight", async () => {
    const { table, fetch, lists } = setup([rec("1", "a", 0), rec("2", "b")]);
    // Shows key 1 as matching until the Core applies its edit, as the action
    // controller does.
    const bases = new Map<string, Rec>();
    table.intercept({
      base: (key) => bases.get(key),
      apply: (key, value) => {
        if (key !== "1") return value;
        bases.set(key, value);
        return { ...value, value: 1 };
      },
      keys: () => bases.keys(),
    });
    table.set("1", rec("1", "a", 0));
    const list = lists.list({ min: 1, order: byName, limit: 5 });
    list.onChange(() => {});
    const { promise: answered, resolve: answer } = Promise.withResolvers<void>();
    const fetchCore = fetch.getMockImplementation();
    assertDefined(fetchCore);
    // The Core answers for the base, which the edit does not reach yet.
    fetch.mockImplementationOnce(async (q) => {
      const page = await fetchCore(q);
      await answered;
      return page;
    });
    const retrieving = list.retrieve();
    await expect.poll(() => fetch).toHaveBeenCalled();
    // The echo of the edit lands before the page, so the edit is no longer pending.
    bases.delete("1");
    table.renotify("1");
    answer();
    await retrieving;
    expect(names(list.getCached())).toEqual(["a", "b"]);
  });

  describe("search", () => {
    const searching = async (records: Rec[], limit = 2) => {
      const s = setup(records);
      const handler = vi.fn();
      const list = s.lists.list({ searchTerm: "a", limit });
      list.onChange(handler);
      await list.retrieve();
      return { ...s, list, handler };
    };

    it("should keep the order of the Core", async () => {
      const { list } = await searching([rec("2", "ab"), rec("1", "ac")]);
      expect(names(list.getCached())).toEqual(["ab", "ac"]);
    });

    it("should fetch again on a change in the table", async () => {
      const { table, list, fetch, core } = await searching([rec("1", "ab")]);
      core.records.push(rec("2", "ac"));
      table.set("2", rec("2", "ac"));
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should not fetch again when another list finds new records", async () => {
      const { lists, list, fetch } = await searching([rec("1", "ab"), rec("2", "c")]);
      await lists.list({ order: byName }).retrieve();
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 2));
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(names(list.getCached())).toEqual(["ab"]);
    });

    it("should fetch again when another list fetches a changed record", async () => {
      const { lists, list, fetch, core } = await searching([rec("1", "ab")]);
      core.records = [rec("1", "ab", 5), rec("2", "ac")];
      await lists.list({ order: byName }).retrieve();
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("should fetch again when the stream sets a record a fetch found", async () => {
      const { lists, list, table, fetch, core } = await searching([rec("1", "ab")]);
      core.records.push(rec("2", "ac"));
      await lists.list({ order: byName }).retrieve();
      table.mirrorSet("2", rec("2", "ac"));
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 2));
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("should fetch again after a write that leaves a record as it was", async () => {
      const { table, list, fetch, core } = await searching([rec("1", "ab")]);
      table.set("2", rec("2", "ac"));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await mustAt(fetch.mock.results, 1).value;
      expect(names(list.getCached())).toEqual(["ab"]);
      core.records.push(rec("2", "ac"));
      table.set("2", rec("2", "ac"));
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("should fetch again after a write during a fetch", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "ab")]);
      table.set("2", rec("2", "ac"));
      const list = lists.list({ searchTerm: "a", limit: 2 });
      list.onChange(vi.fn());
      fetch.mockImplementationOnce(async () => {
        core.records.push(rec("2", "ac"));
        table.set("2", rec("2", "ac"));
        return [rec("1", "ab")];
      });
      await list.retrieve();
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should fetch once for writes inside one debounce", async () => {
      const { table, fetch } = await searching([rec("1", "ab")]);
      table.set("2", rec("2", "ac"));
      table.set("2", rec("2", "ac"));
      table.stampWrite("2");
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 3));
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should not fetch an unmaintained search after a write", async () => {
      const { lists, table, fetch } = setup([rec("1", "ab")]);
      table.set("2", rec("2", "ac"));
      await lists.list({ searchTerm: "a", limit: 2 }).retrieve();
      table.set("2", rec("2", "ac"));
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 3));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should show a change to a member at once", async () => {
      const { table, handler } = await searching([rec("1", "ab")]);
      table.set("1", rec("1", "ab", 5));
      expect(handler.mock.lastCall?.[0].records).toEqual([rec("1", "ab", 5)]);
    });

    it("should double its limit to grow", async () => {
      const records = Array.from({ length: 10 }, (_, i) => rec(`${i}`, `a${i}`));
      const { list, fetch } = await searching(records);
      const window = await list.more(1);
      expect(window.records).toHaveLength(4);
      expect(fetch).toHaveBeenLastCalledWith({ searchTerm: "a", limit: 4 }, undefined);
    });

    it("should stop growing at the most records a search returns", async () => {
      const records = Array.from({ length: list.MAX_SEARCH_LIMIT + 1 }, (_, i) =>
        rec(`${i}`, `a${i}`),
      );
      const { list: search, fetch } = await searching(records, list.MAX_SEARCH_LIMIT);
      await search.more(10);
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(search.getCached()?.end).not.toBeNull();
    });

    it("should fetch again on a change during its first fetch", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "ab")]);
      const list = lists.list({ searchTerm: "a", limit: 2 });
      list.onChange(vi.fn());
      fetch.mockImplementationOnce(async () => {
        core.records.push(rec("2", "ac"));
        table.set("2", rec("2", "ac"));
        return [rec("1", "ab")];
      });
      await list.retrieve();
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should treat an empty search term as no search", async () => {
      const { lists, fetch } = setup([rec("1", "b"), rec("2", "a")]);
      const window = await lists.list({ searchTerm: "", order: byName }).retrieve();
      expect(names(window)).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledWith(
        { order: byName, limit: undefined },
        undefined,
      );
    });
  });

  describe("watched tables", () => {
    const setupWatched = (records: Rec[], contentOnly = false) => {
      const statuses = new query.Table<string, { key: string; variant: string }>({
        name: "documents",
        onError: () => {},
      });
      const table = new query.Table<string, Rec>({
        name: "documents",
        onError: () => {},
      });
      const { core, fetch } = createCore(records);
      const lists = new list.Lists<
        Q,
        Rec & { variant?: string },
        string,
        Rec,
        Cursor,
        Order
      >(
        {
          name: "thing",
          table,
          fetch,
          compose: (r) => ({ ...r, variant: statuses.get(r.key)?.variant }),
          // A pending status leaves the match undecided, and a hidden one rejects it.
          matches: (r, q) => {
            const variant = statuses.get(r.key)?.variant;
            if (variant === "pending") return null;
            return variant !== "hidden" && matches(r, q);
          },
          cursor,
          compare: compareCursors,
          // A status of variant "refetch" invalidates every window.
          triggers: [
            query.trigger(
              statuses,
              (event) =>
                event.variant === "set" && event.value.variant === "refetch"
                  ? "refetch"
                  : [event.key],
              { contentOnly },
            ),
          ],
        },
        { teardownGrace: TimeSpan.ZERO },
      );
      return { statuses, table, core, fetch, lists };
    };

    it("should fill a window that a watched change leaves short", async () => {
      const { statuses, core, lists } = setupWatched([
        rec("1", "a"),
        rec("2", "b"),
        rec("3", "c"),
      ]);
      const list = lists.list({ order: byName, limit: 1 });
      const release = list.onChange(() => {});
      await list.retrieve();
      core.records = core.records.filter((r) => r.key !== "1");
      statuses.set("1", { key: "1", variant: "hidden" });
      await expect.poll(() => names(list.getCached())).toEqual(["b"]);
      release();
    });

    it("should compose a member again when a watched table changes it", async () => {
      const { statuses, lists } = setupWatched([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      const handler = vi.fn();
      const release = list.onChange(handler);
      await list.retrieve();
      handler.mockClear();
      statuses.set("3", { key: "3", variant: "error" });
      expect(handler).not.toHaveBeenCalled();
      statuses.set("1", { key: "1", variant: "error" });
      expect(list.getCached()?.records.map((r) => r.variant)).toEqual([
        "error",
        undefined,
      ]);
      expect(handler).toHaveBeenCalledTimes(1);
      release();
    });

    it("should keep the composed records of members that a watched change leaves", async () => {
      const { statuses, lists } = setupWatched([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      const [a, b] = (await list.retrieve()).records;
      statuses.set("1", { key: "1", variant: "error" });
      const next = list.getCached()?.records ?? [];
      const nextA = mustAt(next, 0);
      const nextB = mustAt(next, 1);
      expect(nextA).not.toBe(a);
      expect(nextA.variant).toEqual("error");
      expect(nextB).toBe(b);
      release();
    });

    it("should keep the composed records of members that a table change leaves", async () => {
      const { table, lists } = setupWatched([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      const [a, b] = (await list.retrieve()).records;
      table.set("1", rec("1", "a", 2));
      const next = list.getCached()?.records ?? [];
      const nextA = mustAt(next, 0);
      const nextB = mustAt(next, 1);
      expect(nextA).not.toBe(a);
      expect(nextA.value).toEqual(2);
      expect(nextB).toBe(b);
      release();
    });

    it("should compose a member again that an undecided match drops and a refetch admits", async () => {
      const { statuses, fetch, lists } = setupWatched([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      await list.retrieve();
      statuses.set("1", { key: "1", variant: "pending" });
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(list.getCached()?.records.map((r) => r.variant)).toEqual([
        "pending",
        undefined,
      ]);
      release();
    });

    it("should compose every member again after a watched change while unwatched", async () => {
      const { statuses, table, lists } = setupWatched([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      await list.retrieve();
      release();
      statuses.set("1", { key: "1", variant: "error" });
      table.set("2", rec("2", "b", 2));
      expect(list.getCached()?.records.map((r) => [r.variant, r.value])).toEqual([
        ["error", 1],
        [undefined, 2],
      ]);
    });

    it("should compose a member again after a watched change while unwatched", async () => {
      const { statuses, lists } = setupWatched([rec("1", "a")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      await list.retrieve();
      release();
      statuses.set("1", { key: "1", variant: "error" });
      expect(list.getCached()?.records[0]?.variant).toEqual("error");
    });

    it("should fetch a search again when a watched change can change its matches", async () => {
      const { statuses, fetch, lists } = setupWatched([rec("1", "ab")]);
      const list = lists.list({ searchTerm: "a" });
      list.onChange(vi.fn());
      await list.retrieve();
      statuses.set("1", { key: "1", variant: "error" });
      await list.retrieve();
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should fetch a search again after a watched change during its first fetch", async () => {
      const { statuses, core, fetch, lists } = setupWatched([rec("1", "ab")]);
      const list = lists.list({ searchTerm: "a" });
      const release = list.onChange(vi.fn());
      fetch.mockImplementationOnce(async () => {
        const page = [rec("1", "ab")];
        core.records.push(rec("2", "ac"));
        statuses.set("2", { key: "2", variant: "error" });
        return page;
      });
      await list.retrieve();
      expect(names(await list.retrieve())).toEqual(["ab", "ac"]);
      release();
    });

    it("should fetch a window again after a watched refetch during its first fetch", async () => {
      const { statuses, core, fetch, lists } = setupWatched([rec("1", "a")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(vi.fn());
      fetch.mockImplementationOnce(async () => {
        const page = [rec("1", "a")];
        core.records.push(rec("2", "b"));
        statuses.set("9", { key: "9", variant: "refetch" });
        return page;
      });
      await list.retrieve();
      expect(names(await list.retrieve())).toEqual(["a", "b"]);
      release();
    });

    it("should admit a key that a watched change matches during the first fetch", async () => {
      const { statuses, table, fetch, lists } = setupWatched([rec("1", "a")]);
      table.set("2", rec("2", "b"));
      statuses.set("2", { key: "2", variant: "hidden" });
      const list = lists.list({ order: byName });
      const release = list.onChange(vi.fn());
      fetch.mockImplementationOnce(async () => {
        const page = [rec("1", "a")];
        statuses.set("2", { key: "2", variant: "error" });
        return page;
      });
      expect(names(await list.retrieve())).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledTimes(1);
      release();
    });

    it("should compose a search again without a fetch on a content-only change", async () => {
      const { statuses, fetch, lists } = setupWatched([rec("1", "ab")], true);
      const list = lists.list({ searchTerm: "a" });
      list.onChange(vi.fn());
      await list.retrieve();
      statuses.set("1", { key: "1", variant: "error" });
      expect(list.getCached()?.records[0]?.variant).toEqual("error");
      await list.retrieve();
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should fetch a window again when a watched table changed while unwatched", async () => {
      const { statuses, fetch, lists } = setupWatched([rec("1", "a")]);
      const list = lists.list({ order: byName });
      const release = list.onChange(() => {});
      await list.retrieve();
      release();
      statuses.set("1", { key: "1", variant: "error" });
      const before = fetch.mock.calls.length;
      const again = list.onChange(() => {});
      await expect.poll(() => fetch.mock.calls.length).toBe(before + 1);
      expect(list.getCached()?.records[0]?.variant).toEqual("error");
      again();
    });
  });

  describe("maintenance", () => {
    it("should refetch a maintained window at its size on a new epoch", async () => {
      let bump = (_: number): void => {};
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")], {
        onEpoch: (callback) => {
          bump = callback;
          return () => {};
        },
      });
      const list = lists.list({ order: byName, limit: 1 });
      list.onChange(vi.fn());
      await list.retrieve();
      await list.more(1);
      bump(2);
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      expect(fetch).toHaveBeenLastCalledWith({ order: byName, limit: 2 }, undefined);
    });

    it("should keep a window whole when a new epoch refetches it", async () => {
      let bump = (_: number): void => {};
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")], {
        onEpoch: (callback) => {
          bump = callback;
          return () => {};
        },
      });
      const list = lists.list({ order: byName, limit: 2 });
      list.onChange(vi.fn());
      await list.retrieve();
      expect((await list.more(2)).end).toBeNull();
      bump(2);
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      const window = await list.retrieve();
      expect(names(window)).toEqual(["a", "b", "c"]);
      expect(window.end).toBeNull();
      expect(fetch).toHaveBeenLastCalledWith({ order: byName, limit: 4 }, undefined);
    });

    it("should refetch a maintained window on a miss", async () => {
      let miss = (): void => {};
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b")], {
        onMissed: (callback) => {
          miss = callback;
          return () => {};
        },
      });
      const list = lists.list({ order: byName });
      list.onChange(vi.fn());
      await list.retrieve();
      miss();
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
    });

    describe("failed refetch", () => {
      // The waits of the three retries, and the debounce before the first refetch.
      const retryWaits = TimeSpan.seconds(1 + 2 + 4 + 1).milliseconds;
      const setupFailing = () => {
        let miss = (): void => {};
        const setUp = setup([rec("1", "a")], {
          onMissed: (callback) => {
            miss = callback;
            return () => {};
          },
        });
        return { ...setUp, miss: () => miss() };
      };

      it("should retry a failed refetch until it succeeds", async () => {
        const { lists, core, fetch, miss } = setupFailing();
        const list = lists.list({ order: byName });
        list.onChange(vi.fn());
        await list.retrieve();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        core.records = [rec("1", "b")];
        fetch.mockRejectedValueOnce(new Error("internal"));
        fetch.mockRejectedValueOnce(new Error("internal"));
        miss();
        await vi.advanceTimersByTimeAsync(retryWaits);
        expect(fetch).toHaveBeenCalledTimes(4);
        expect(names(list.getCached())).toEqual(["b"]);
      });

      it("should fetch on the next read once the retries run out", async () => {
        const { lists, fetch, miss } = setupFailing();
        const list = lists.list({ order: byName });
        list.onChange(vi.fn());
        await list.retrieve();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        for (let i = 0; i < 4; i++) fetch.mockRejectedValueOnce(new Error("internal"));
        miss();
        await vi.advanceTimersByTimeAsync(retryWaits);
        expect(fetch).toHaveBeenCalledTimes(5);
        await vi.advanceTimersByTimeAsync(retryWaits);
        expect(fetch).toHaveBeenCalledTimes(5);
        await list.retrieve();
        expect(fetch).toHaveBeenCalledTimes(6);
      });

      it("should refetch after the debounce when a change lands during a retry wait", async () => {
        const { lists, core, fetch, miss } = setupFailing();
        const list = lists.list({ order: byName });
        list.onChange(vi.fn());
        await list.retrieve();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        fetch.mockRejectedValueOnce(new Error("internal"));
        miss();
        await vi.advanceTimersByTimeAsync(space.DEFAULT_DEBOUNCE.milliseconds);
        expect(fetch).toHaveBeenCalledTimes(2);
        core.records = [rec("1", "b")];
        miss();
        await vi.advanceTimersByTimeAsync(space.DEFAULT_DEBOUNCE.milliseconds);
        expect(fetch).toHaveBeenCalledTimes(3);
        expect(names(list.getCached())).toEqual(["b"]);
      });

      it("should not retry after the lists close", async () => {
        const { lists, fetch, miss } = setupFailing();
        const list = lists.list({ order: byName });
        list.onChange(vi.fn());
        await list.retrieve();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        fetch.mockRejectedValue(new Error("internal"));
        miss();
        await vi.advanceTimersByTimeAsync(space.DEFAULT_DEBOUNCE.milliseconds);
        lists.close();
        await vi.advanceTimersByTimeAsync(retryWaits);
        expect(fetch).toHaveBeenCalledTimes(2);
      });

      it("should not retry a refetch that the Core could not answer", async () => {
        const { lists, fetch, miss } = setupFailing();
        const list = lists.list({ order: byName });
        list.onChange(vi.fn());
        await list.retrieve();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        fetch.mockRejectedValue(new Unreachable());
        miss();
        await vi.advanceTimersByTimeAsync(retryWaits);
        expect(fetch).toHaveBeenCalledTimes(2);
      });

      describe("report", () => {
        // A trigger that does not cover the window, so a failed refetch is reported.
        const setupReported = async () => {
          let miss = (): void => {};
          const onError = vi.fn();
          const table = new query.Table<string, Rec>({
            name: "documents",
            onError: () => {},
          });
          const { fetch } = createCore([rec("1", "a")]);
          const lists = new list.Lists<Q, Rec, string, Rec, Cursor, Order>(
            {
              name: "thing",
              table,
              fetch,
              compose: (r) => r,
              matches,
              cursor,
              compare: compareCursors,
              triggers: [
                { attach: () => () => {}, version: () => 0, covers: () => false },
              ],
            },
            {
              teardownGrace: TimeSpan.ZERO,
              onError,
              onMissed: (callback) => {
                miss = callback;
                return () => {};
              },
            },
          );
          const l = lists.list({ order: byName });
          l.onChange(vi.fn());
          await l.retrieve();
          vi.useFakeTimers();
          onTestFinished(() => {
            vi.useRealTimers();
          });
          fetch.mockRejectedValue(new Error("internal"));
          return { fetch, onError, miss: () => miss() };
        };

        it("should report once, only after the last retry fails", async () => {
          const { fetch, onError, miss } = await setupReported();
          miss();
          await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1 + 2 + 1).milliseconds);
          expect(fetch).toHaveBeenCalledTimes(4);
          expect(onError).not.toHaveBeenCalled();
          await vi.advanceTimersByTimeAsync(TimeSpan.seconds(4).milliseconds);
          expect(fetch).toHaveBeenCalledTimes(5);
          expect(onError).toHaveBeenCalledOnce();
        });

        it("should keep the retry count when changes land during the retries", async () => {
          const { onError, miss } = await setupReported();
          for (let i = 0; i < 5; i++) {
            miss();
            await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(500).milliseconds);
          }
          expect(onError).toHaveBeenCalledOnce();
        });
      });
    });

    it("should size a new epoch's refetch of an unread window to its subscriber", async () => {
      let bump = (_: number): void => {};
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b"), rec("3", "c")], {
        onEpoch: (callback) => {
          bump = callback;
          return () => {};
        },
      });
      const list = lists.list({ order: byName, limit: 2 });
      list.onChange(vi.fn());
      bump(2);
      await expect.poll(() => names(list.getCached())).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledExactlyOnceWith(
        { order: byName, limit: 2 },
        undefined,
      );
    });

    it("should refetch on resubscribe after a change it missed", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      list.onChange(vi.fn())();
      await list.retrieve();
      core.records.push(rec("2", "b"));
      table.set("2", rec("2", "b"));
      list.onChange(vi.fn());
      await expect.poll(() => names(list.getCached())).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should refetch a search on resubscribe after a change in its grace window", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "ab")], {
        teardownGrace: TimeSpan.minutes(1),
      });
      const list = lists.list({ searchTerm: "a" });
      list.onChange(vi.fn())();
      await list.retrieve();
      core.records.push(rec("2", "ac"));
      table.set("2", rec("2", "ac"));
      list.onChange(vi.fn());
      await expect.poll(() => names(list.getCached())).toEqual(["ab", "ac"]);
      expect(fetch).toHaveBeenCalledTimes(2);
      lists.close();
    });

    it("should fetch a search again after its refetch fails", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "ab")]);
      const list = lists.list({ searchTerm: "a" });
      const release = list.onChange(vi.fn());
      await list.retrieve();
      core.records.push(rec("2", "ac"));
      fetch.mockRejectedValueOnce(new Error("unreachable"));
      table.set("1", rec("1", "ab", 2));
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      expect(names(await list.retrieve())).toEqual(["ab", "ac"]);
      release();
    });

    it("should fetch a search again after a change during a fetch in its grace window", async () => {
      const { lists, fetch, core } = setup([rec("1", "ab")], {
        teardownGrace: TimeSpan.minutes(1),
      });
      const list = lists.list({ searchTerm: "a" });
      list.onChange(vi.fn())();
      await list.retrieve();
      lists.refetchMatching(() => true);
      fetch.mockImplementationOnce(async () => {
        const page = [rec("1", "ab")];
        core.records.push(rec("2", "ac"));
        lists.refetchMatching(() => true);
        return page;
      });
      await list.retrieve();
      expect(names(await list.retrieve())).toEqual(["ab", "ac"]);
      lists.close();
    });

    it("should not refetch a search after its last subscriber leaves", async () => {
      const { lists, table, fetch } = setup([rec("1", "ab")], {
        teardownGrace: TimeSpan.minutes(1),
      });
      const list = lists.list({ searchTerm: "a" });
      const release = list.onChange(vi.fn());
      await list.retrieve();
      table.set("2", rec("2", "ac"));
      release();
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 2));
      expect(fetch).toHaveBeenCalledTimes(1);
      lists.close();
    });

    it("should not fetch again on subscribe after an unmaintained fetch", async () => {
      const { lists, fetch } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      await list.retrieve();
      list.onChange(vi.fn());
      await list.retrieve();
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should refetch on subscribe after a change during an unmaintained fetch", async () => {
      const { lists, table, fetch, core } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      fetch.mockImplementationOnce(async () => {
        core.records.push(rec("2", "b"));
        table.set("2", rec("2", "b"));
        return [rec("1", "a")];
      });
      await list.retrieve();
      list.onChange(vi.fn());
      await expect.poll(() => names(list.getCached())).toEqual(["a", "b"]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should drop a record deleted while unmaintained on resubscribe", async () => {
      const { lists, table, core } = setup([rec("1", "a"), rec("2", "b")]);
      const list = lists.list({ order: byName });
      list.onChange(vi.fn())();
      await list.retrieve();
      core.records = core.records.filter(({ key }) => key !== "2");
      table.delete("2");
      list.onChange(vi.fn());
      core.records.push(rec("3", "c"));
      table.set("3", rec("3", "c"));
      expect(names(list.getCached())).toEqual(["a", "c"]);
    });

    it("should release the records it holds on close", async () => {
      const { lists, table } = setup([rec("1", "a")]);
      const list = lists.list({ order: byName });
      list.onChange(vi.fn());
      await list.retrieve();
      table.trim(0);
      expect(table.trim(0)).toEqual([]);
      lists.close();
      expect(table.trim(0)).toEqual(["1"]);
    });

    it("should discard the window on reset and fetch a read in flight again", async () => {
      const { lists, fetch } = setup([rec("1", "a"), rec("2", "b")]);
      const handler = vi.fn();
      const list = lists.list({ order: byName, limit: 1 });
      list.onChange(handler);
      await list.retrieve();
      const page = Promise.withResolvers<Rec[]>();
      fetch.mockImplementationOnce(async () => await page.promise);
      const more = list.more(1);
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      lists.reset();
      expect(handler).toHaveBeenLastCalledWith(undefined);
      expect(list.getCached()).toBeUndefined();
      page.resolve([rec("2", "b")]);
      expect(names(await more)).toEqual(["a"]);
      expect(fetch).toHaveBeenLastCalledWith({ order: byName, limit: 1 }, undefined);
    });

    it("should report a handler that throws", async () => {
      const onError = vi.fn();
      const { lists, table } = setup([rec("1", "a")], { onError });
      const list = lists.list({ order: byName });
      list.onChange(() => {
        throw new Error("boom");
      });
      await list.retrieve();
      table.set("2", rec("2", "b"));
      expect(onError).toHaveBeenCalledWith(
        expect.objectContaining({
          message: "Failed to show a change",
          subject: "Documents",
          description:
            "Views of documents may not show the latest data. Reload the window to " +
            "refresh them.",
        }),
      );
    });
  });

  describe("close", () => {
    it("should notify no subscriber of a fetch that ends after a close", async () => {
      const { lists, fetch } = setup([rec("1", "a")]);
      const handler = vi.fn();
      const list = lists.list({ order: byName });
      list.onChange(handler);
      const page = Promise.withResolvers<Rec[]>();
      fetch.mockImplementationOnce(async () => await page.promise);
      const reading = list.retrieve();
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      lists.close();
      page.resolve([rec("1", "a")]);
      expect(names(await reading)).toEqual(["a"]);
      expect(handler).not.toHaveBeenCalled();
    });

    it("should fetch nothing after a close for a change during a search fetch", async () => {
      const { lists, table, fetch } = setup([rec("1", "ab")]);
      const list = lists.list({ searchTerm: "a" });
      list.onChange(vi.fn());
      const page = Promise.withResolvers<Rec[]>();
      fetch.mockImplementationOnce(async () => await page.promise);
      const reading = list.retrieve();
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      table.set("2", rec("2", "ac"));
      lists.close();
      page.resolve([rec("1", "ab")]);
      await reading;
      await sleep.sleep(TimeSpan.milliseconds(space.DEFAULT_DEBOUNCE.milliseconds * 2));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should set no timer when a subscriber leaves after a close", () => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const { lists } = setup([], { teardownGrace: TimeSpan.minutes(1) });
      const release = lists.list({ order: byName }).onChange(vi.fn());
      lists.close();
      release();
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should notify no subscriber that joins a list maintained before the close", async () => {
      const { table, lists } = setup([rec("1", "a")]);
      const kept = lists.list({ order: byName });
      kept.onChange(vi.fn());
      await kept.retrieve();
      lists.close();
      const late = vi.fn();
      kept.onChange(late);
      table.set("2", rec("2", "b"));
      expect(late).not.toHaveBeenCalled();
    });

    it("should fetch nothing and set no timer for a change after a subscriber joins a search list maintained before the close", async () => {
      const { table, lists, fetch } = setup([rec("1", "a")]);
      const kept = lists.list({ searchTerm: "a" });
      kept.onChange(vi.fn());
      await kept.retrieve();
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      lists.close();
      kept.onChange(vi.fn());
      table.set("2", rec("2", "ab"));
      expect(vi.getTimerCount()).toBe(0);
      await vi.advanceTimersByTimeAsync(10 * space.DEFAULT_DEBOUNCE.milliseconds);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should notify no subscriber that joins a list read but never maintained before the close", async () => {
      const { table, lists } = setup([rec("1", "a")]);
      const kept = lists.list({ order: byName });
      await kept.retrieve();
      lists.close();
      const late = vi.fn();
      kept.onChange(late);
      table.set("2", rec("2", "b"));
      expect(late).not.toHaveBeenCalled();
    });
  });
});
