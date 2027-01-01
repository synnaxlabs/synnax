// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { query } from "@/query";
import { util } from "@/util";

interface Entry {
  key: string;
  name: string;
}

const createTable = (errors: Error[] = []): query.Table<string, Entry> =>
  new query.Table<string, Entry>({
    name: "documents",
    onError: (err) => errors.push(err),
  });

describe("subscribe utils", () => {
  describe("onDelete", () => {
    it("should pass the key of each deleted entry", () => {
      const table = createTable();
      table.set([
        { key: "a", name: "A" },
        { key: "b", name: "B" },
      ]);
      const deleted: string[] = [];
      util.onDelete(table, (key) => deleted.push(key));
      table.delete(["a", "b"]);
      expect(deleted).toEqual(["a", "b"]);
    });

    it("should skip sets", () => {
      const table = createTable();
      const deleted: string[] = [];
      util.onDelete(table, (key) => deleted.push(key));
      table.set({ key: "a", name: "A" });
      table.set({ key: "a", name: "B" });
      expect(deleted).toEqual([]);
    });

    it("should pass the key of a delete the table did not hold", () => {
      const table = createTable();
      const deleted: string[] = [];
      util.onDelete(table, (key) => deleted.push(key));
      table.delete("unknown");
      expect(deleted).toEqual(["unknown"]);
    });

    it("should call nothing for an empty batch", () => {
      const table = createTable();
      const deleted: string[] = [];
      util.onDelete(table, (key) => deleted.push(key));
      table.delete([]);
      expect(deleted).toEqual([]);
    });

    it("should pass the key when a rollback removes a new entry", () => {
      const table = createTable();
      const deleted: string[] = [];
      util.onDelete(table, (key) => deleted.push(key));
      const rollback = table.set({ key: "a", name: "A" });
      rollback();
      expect(deleted).toEqual(["a"]);
    });

    it("should stop calling the handler after the destructor runs", () => {
      const table = createTable();
      const deleted: string[] = [];
      const stop = util.onDelete(table, (key) => deleted.push(key));
      table.delete("a");
      stop();
      table.delete("b");
      expect(deleted).toEqual(["a"]);
    });

    it("should report an error from the handler to the table", () => {
      const errors: Error[] = [];
      const table = createTable(errors);
      util.onDelete(table, () => {
        throw new Error("handler failed");
      });
      table.delete("a");
      expect(errors).toHaveLength(1);
      expect(mustAt(errors, 0).cause).toEqual(new Error("handler failed"));
    });
  });

  describe("onSet", () => {
    it("should mark a value new to the table as added", () => {
      const table = createTable();
      const seen: Array<[Entry, query.SetOrigin, boolean]> = [];
      util.onSet(table, (value, origin, added) => seen.push([value, origin, added]));
      table.set({ key: "a", name: "A" });
      expect(seen).toEqual([[{ key: "a", name: "A" }, "local", true]]);
    });

    it("should not mark a change to a held value as added", () => {
      const table = createTable();
      table.set({ key: "a", name: "A" });
      const seen: Array<[string, boolean]> = [];
      util.onSet(table, (value, _, added) => seen.push([value.name, added]));
      table.set({ key: "a", name: "B" });
      expect(seen).toEqual([["B", false]]);
    });

    it("should pass the origin of a fetched value", () => {
      const table = createTable();
      const origins: query.SetOrigin[] = [];
      util.onSet(table, (_, origin) => origins.push(origin));
      table.ingest({ key: "a", name: "A" });
      expect(origins).toEqual(["fetch"]);
    });

    it("should pass the origin of a relayed value", () => {
      const table = createTable();
      const origins: query.SetOrigin[] = [];
      util.onSet(table, (_, origin) => origins.push(origin));
      table.relay({ key: "a", name: "A" }, "stream");
      expect(origins).toEqual(["stream"]);
    });

    it("should skip deletes", () => {
      const table = createTable();
      table.set({ key: "a", name: "A" });
      const seen: Entry[] = [];
      util.onSet(table, (value) => seen.push(value));
      table.delete("a");
      table.delete("unknown");
      expect(seen).toEqual([]);
    });

    it("should skip a set equal to the held value", () => {
      const table = createTable();
      table.set({ key: "a", name: "A" });
      const seen: Entry[] = [];
      util.onSet(table, (value) => seen.push(value));
      table.set({ key: "a", name: "A" });
      expect(seen).toEqual([]);
    });

    it("should call nothing for an empty batch", () => {
      const table = createTable();
      const seen: Entry[] = [];
      util.onSet(table, (value) => seen.push(value));
      table.set([]);
      expect(seen).toEqual([]);
    });

    it("should stop calling the handler after the destructor runs", () => {
      const table = createTable();
      const seen: string[] = [];
      const stop = util.onSet(table, (value) => seen.push(value.key));
      table.set({ key: "a", name: "A" });
      stop();
      table.set({ key: "b", name: "B" });
      expect(seen).toEqual(["a"]);
    });

    it("should report an error from the handler to the table", () => {
      const errors: Error[] = [];
      const table = createTable(errors);
      util.onSet(table, () => {
        throw new Error("handler failed");
      });
      table.set({ key: "a", name: "A" });
      expect(errors).toHaveLength(1);
      expect(mustAt(errors, 0).cause).toEqual(new Error("handler failed"));
    });
  });
});
