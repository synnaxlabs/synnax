// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { query } from "@/query";
import { list } from "@/query/list";
import { space } from "@/query/space";

interface Rec {
  key: string;
  name: string;
}
type Order = { field: "name" };
type Cursor = { key: string; name?: string };
type Q = { limit?: number; order?: Order; after?: Cursor; searchTerm?: string };

const rec = (key: string, name: string): Rec => ({ key, name });
const cursor = (r: Rec): Cursor => ({ key: r.key, name: r.name });
const compare = (a: Cursor, b: Cursor): number =>
  (a.name ?? "").localeCompare(b.name ?? "") || a.key.localeCompare(b.key);

const setup = () => {
  const table = new query.Table<string, Rec>({ name: "documents", onError: () => {} });
  const records = [rec("1", "a")];
  const fetch = vi.fn(async (q: Q): Promise<Rec[]> => {
    const held = records.filter(
      (r) => q.searchTerm == null || r.name.includes(q.searchTerm),
    );
    return held.sort((a, b) => compare(cursor(a), cursor(b)));
  });
  const lists = new list.Lists<Q, Rec, string, Rec, Cursor, Order>(
    {
      name: "thing",
      table,
      fetch,
      compose: (r) => r,
      matches: () => true,
      cursor,
      compare,
    },
    { teardownGrace: TimeSpan.ZERO, onError: () => {} },
  );
  return { table, fetch, lists };
};

const debounce = space.DEFAULT_DEBOUNCE.milliseconds;

describe("Check: a list kept past a close", () => {
  it("should notify no subscriber that joins a list maintained before the close", async () => {
    const { table, lists } = setup();
    const kept = lists.list({ order: { field: "name" } });
    kept.onChange(vi.fn());
    await kept.retrieve();
    lists.close();
    const late = vi.fn();
    kept.onChange(late);
    table.set("2", rec("2", "b"));
    expect(late).not.toHaveBeenCalled();
  });

  it("should fetch nothing and set no timer for a change after a subscriber joins a search list maintained before the close", async () => {
    const { table, lists, fetch } = setup();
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
    await vi.advanceTimersByTimeAsync(10 * debounce);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("should notify no subscriber that joins a list read but never maintained before the close", async () => {
    const { table, lists } = setup();
    const kept = lists.list({ order: { field: "name" } });
    await kept.retrieve();
    lists.close();
    const late = vi.fn();
    kept.onChange(late);
    table.set("2", rec("2", "b"));
    expect(late).not.toHaveBeenCalled();
  });
});
