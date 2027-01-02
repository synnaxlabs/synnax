// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { query } from "@/query";

describe("optimistic", () => {
  it("returns the commit result and keeps the optimistic state", async () => {
    const rollback = vi.fn();
    const result = await query.optimistic({
      rollbacks: [rollback],
      commit: async () => "committed",
    });
    expect(result).toEqual("committed");
    expect(rollback).not.toHaveBeenCalled();
  });

  it("runs the rollbacks in reverse order and rethrows when commit fails", async () => {
    const order: string[] = [];
    await expect(
      query.optimistic({
        rollbacks: [() => order.push("first"), () => order.push("second")],
        commit: async () => {
          throw new Error("send failed");
        },
      }),
    ).rejects.toThrow("send failed");
    expect(order).toEqual(["second", "first"]);
  });

  it("notifies onOptimistic after capturing rollbacks and before commit", async () => {
    const order: string[] = [];
    await query.optimistic({
      rollbacks: [() => order.push("rollback")],
      onOptimistic: () => {
        order.push("optimistic");
      },
      commit: async () => order.push("commit"),
    });
    expect(order).toEqual(["optimistic", "commit"]);
  });

  it("rolls back and skips commit when onOptimistic fails", async () => {
    const rollback = vi.fn();
    const commit = vi.fn(async () => "committed");
    await expect(
      query.optimistic({
        rollbacks: [rollback],
        onOptimistic: async () => {
          throw new Error("tab failed to open");
        },
        commit,
      }),
    ).rejects.toThrow("tab failed to open");
    expect(rollback).toHaveBeenCalledTimes(1);
    expect(commit).not.toHaveBeenCalled();
  });
});

describe("optimisticDelete", () => {
  interface Doc {
    key: string;
    value: string;
  }
  const DOC: Doc = { key: "k1", value: "ours" };
  const BACK: Doc = { key: "k1", value: "theirs" };

  const openTable = () => {
    const table = new query.Table<string, Doc>({ name: "docs", onError: vi.fn() });
    table.set(DOC);
    return table;
  };

  it("deletes the keys before and after the commit", async () => {
    const table = openTable();
    const drop = vi.spyOn(table, "delete");
    const result = await query.optimisticDelete({
      table,
      keys: "k1",
      commit: async (keys) => {
        expect(table.get("k1")).toBeUndefined();
        expect(drop).toHaveBeenCalledTimes(1);
        return keys;
      },
    });
    expect(result).toEqual(["k1"]);
    expect(drop).toHaveBeenCalledTimes(2);
    expect(table.get("k1")).toBeUndefined();
  });

  it("keeps a record that came back before the answer, and its later sets", async () => {
    const table = openTable();
    await query.optimisticDelete({
      table,
      keys: "k1",
      commit: async () => {
        table.mirrorDelete(["k1"]);
        table.mirrorSet("k1", BACK);
      },
    });
    expect(table.get("k1")).toEqual(BACK);
    table.mirrorSet("k1", { ...BACK, value: "later" });
    expect(table.get("k1")?.value).toEqual("later");
  });

  it("restores the records and rethrows when commit fails", async () => {
    const table = openTable();
    await expect(
      query.optimisticDelete({
        table,
        keys: ["k1", "k2"],
        commit: async () => {
          throw new Error("send failed");
        },
      }),
    ).rejects.toThrow("send failed");
    expect(table.get("k1")).toEqual(DOC);
  });
});

describe("optimisticWrite", () => {
  it("judges each table it writes by the changes of that table", async () => {
    const open = () => {
      const table = new query.Table<string, { key: string }>({
        name: "docs",
        onError: vi.fn(),
      });
      table.set({ key: "k1" });
      return table;
    };
    const [changed, quiet] = [open(), open()];
    await query.optimisticWrite({
      tables: [changed, quiet],
      write: () => {
        changed.delete("k1");
        quiet.delete("k1");
        return () => {};
      },
      commit: async () => {
        changed.mirrorDelete(["k1"]);
        changed.mirrorSet("k1", { key: "k1" });
      },
    });
    expect(changed.get("k1")).toEqual({ key: "k1" });
    expect(quiet.get("k1")).toBeUndefined();
  });
});
