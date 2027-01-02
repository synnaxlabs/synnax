// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { type record, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, type Mock, onTestFinished, vi } from "vitest";
import * as z from "zod";

import {
  AccessDeniedError,
  ExpiredTokenError,
  InternalError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  NotFoundError,
  SessionEndedError,
  UserDisabledError,
} from "@/index";
import { query } from "@/query";

const noopError = (_: Error) => {};
const TABLE_PARAMS = { name: "documents", onError: noopError };

const setEvents = (listener: ReturnType<typeof vi.fn>) =>
  listener.mock.calls.filter(([e]) => e.variant === "set");

describe("Table", () => {
  describe("Basic Operations", () => {
    describe("Set and Get", () => {
      it("should set and get a value", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        expect(table.get("key1")).toBe("value1");
      });

      it("should set a single value with key property", () => {
        interface KeyedValue extends record.Keyed<string> {
          key: string;
          value: string;
        }
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);

        const item: KeyedValue = { key: "key1", value: "value1" };
        table.set(item.key, item);

        expect(table.get("key1")).toEqual({ key: "key1", value: "value1" });
      });

      it("should set multiple values with key property via keyed-object set", () => {
        interface KeyedValue extends record.Keyed<string> {
          key: string;
          value: string;
        }
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);

        const items: KeyedValue[] = [
          { key: "key1", value: "value1" },
          { key: "key2", value: "value2" },
          { key: "key3", value: "value3" },
        ];
        table.set(items);

        expect(table.get("key1")).toEqual({ key: "key1", value: "value1" });
        expect(table.get("key2")).toEqual({ key: "key2", value: "value2" });
        expect(table.get("key3")).toEqual({ key: "key3", value: "value3" });
      });

      it("should update an existing value", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key1", "value2");
        expect(table.get("key1")).toBe("value2");
      });

      it("should handle setter functions", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "initial");
        table.set("key1", (prev) => `${prev}_updated`);
        expect(table.get("key1")).toBe("initial_updated");
      });

      it("should return undefined for non-existent keys", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        expect(table.get("nonexistent")).toBeUndefined();
      });

      it("should get multiple values by keys array", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key3", "value3");

        const values = table.get(["key1", "key3", "nonexistent"]);
        expect(values).toEqual(["value1", "value3"]);
      });

      it("should filter values using a predicate", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);
        table.set("d", 4);

        const evenValues = table.get((value) => value % 2 === 0);
        expect(evenValues).toEqual([2, 4]);
      });

      it("should not set null values", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key1", () => null as any);
        expect(table.get("key1")).toBe("value1");
      });

      it("should distinguish between the entry key and the value's key field", () => {
        interface ComplexValue extends record.Keyed<string> {
          key: string;
          data: number;
        }

        const table = new query.Table<string, ComplexValue>(TABLE_PARAMS);

        // set keys the entry by its first argument, not the value's key field.
        table.set("explicitKey", { key: "valueKey", data: 100 });
        expect(table.get("explicitKey")).toEqual({ key: "valueKey", data: 100 });

        // Keyed-object set keys each entry by the object's key property.
        table.set([{ key: "derivedKey", data: 200 }]);
        expect(table.get("derivedKey")).toEqual({ key: "derivedKey", data: 200 });

        table.set([
          { key: "arrayKey1", data: 300 },
          { key: "arrayKey2", data: 400 },
        ]);
        expect(table.get("arrayKey1")).toEqual({ key: "arrayKey1", data: 300 });
        expect(table.get("arrayKey2")).toEqual({ key: "arrayKey2", data: 400 });
      });

      it("should handle mixed set operations", () => {
        interface KeyedData extends record.Keyed<string> {
          key: string;
          value: number;
        }

        const table = new query.Table<string, KeyedData>(TABLE_PARAMS);

        table.set("key1", { key: "key1", value: 100 });
        table.set([{ key: "key2", value: 200 }]);
        table.set([
          { key: "key3", value: 300 },
          { key: "key4", value: 400 },
        ]);

        expect(table.get("key1")).toEqual({ key: "key1", value: 100 });
        expect(table.get("key2")).toEqual({ key: "key2", value: 200 });
        expect(table.get("key3")).toEqual({ key: "key3", value: 300 });
        expect(table.get("key4")).toEqual({ key: "key4", value: 400 });
      });
    });

    describe("Ingest", () => {
      interface KeyedValue extends record.Keyed<string> {
        key: string;
        value: string;
      }
      const ifAbsentTable = () =>
        new query.Table<string, KeyedValue>({
          ...TABLE_PARAMS,
          hydrate: "if-absent",
        });

      it("should overwrite entries under the default set mode", () => {
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        table.set([{ key: "key1", value: "original" }]);
        table.ingest({ key: "key1", value: "replacement" });
        expect(table.get("key1")).toEqual({ key: "key1", value: "replacement" });
      });

      it("should count an overwrite as a change, not a discovery", () => {
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        table.set([{ key: "key1", value: "original" }]);
        const listener = vi.fn();
        table.subscribe(listener);
        table.ingest({ key: "key1", value: "replacement" });
        expect(listener).toHaveBeenCalledExactlyOnceWith({
          variant: "set",
          key: "key1",
          value: { key: "key1", value: "replacement" },
          origin: "fetch",
        });
      });

      it("should count a new record as a change when the records changed", () => {
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        const listener = vi.fn();
        table.subscribe(listener);
        table.ingest({ key: "key1", value: "value1" }, { changed: true });
        expect(listener).toHaveBeenCalledExactlyOnceWith({
          variant: "set",
          key: "key1",
          value: { key: "key1", value: "value1" },
          origin: "fetch",
          added: true,
        });
      });

      it("should count the first equal set after a discovery as a change", () => {
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        const value = { key: "key1", value: "value1" };
        table.ingest(value);
        const listener = vi.fn();
        table.subscribe(listener);
        table.set(value);
        table.set(value);
        expect(listener).toHaveBeenCalledExactlyOnceWith({
          variant: "set",
          key: "key1",
          value,
          origin: "local",
        });
      });

      it("should keep a discovery through an equal fetch", () => {
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        const value = { key: "key1", value: "value1" };
        table.ingest(value);
        const listener = vi.fn();
        table.subscribe(listener);
        table.ingest(value);
        expect(listener).not.toHaveBeenCalled();
        table.set(value);
        expect(listener).toHaveBeenCalledExactlyOnceWith({
          variant: "set",
          key: "key1",
          value,
          origin: "local",
        });
      });

      it("should insert a single value when the key is absent", () => {
        const table = ifAbsentTable();
        table.ingest({ key: "key1", value: "value1" });
        expect(table.get("key1")).toEqual({ key: "key1", value: "value1" });
      });

      it("should leave an existing value untouched under if-absent mode", () => {
        const table = ifAbsentTable();
        table.set([{ key: "key1", value: "original" }]);
        table.ingest({ key: "key1", value: "replacement" });
        expect(table.get("key1")).toEqual({ key: "key1", value: "original" });
      });

      it("should insert only the absent keys from an array", () => {
        const table = ifAbsentTable();
        table.set([{ key: "key1", value: "original" }]);
        table.ingest([
          { key: "key1", value: "replacement" },
          { key: "key2", value: "value2" },
        ]);
        expect(table.get("key1")).toEqual({ key: "key1", value: "original" });
        expect(table.get("key2")).toEqual({ key: "key2", value: "value2" });
      });

      it("should not notify subscribers for keys that already exist", () => {
        const table = ifAbsentTable();
        const listener = vi.fn();

        table.set([{ key: "key1", value: "original" }]);
        table.subscribe(listener);
        table.ingest([
          { key: "key1", value: "replacement" },
          { key: "key2", value: "value2" },
        ]);

        expect(listener).toHaveBeenCalledTimes(1);
        expect(listener).toHaveBeenCalledWith({
          variant: "set",
          key: "key2",
          value: { key: "key2", value: "value2" },
          origin: "fetch",
          discovered: true,
          added: true,
        });
      });

      it("should only roll back the keys it inserted", () => {
        const table = ifAbsentTable();
        table.set([{ key: "key1", value: "original" }]);
        const rollback = table.ingest([
          { key: "key1", value: "replacement" },
          { key: "key2", value: "value2" },
        ]);

        rollback();
        expect(table.get("key1")).toEqual({ key: "key1", value: "original" });
        expect(table.get("key2")).toBeUndefined();
      });

      describe("under a key", () => {
        interface Value {
          value: string;
        }
        const table = () => new query.Table<string, Value>(TABLE_PARAMS);

        it("should write the value under the key", () => {
          const t = table();
          t.ingest("key1", { value: "fetched" });
          expect(t.get("key1")).toEqual({ value: "fetched" });
        });

        it("should skip a key written after the stamp", async () => {
          const t = table();
          await t.track(async (since) => {
            t.set("key1", { value: "renamed" });
            t.ingest("key1", { value: "old" }, { since });
            t.ingest("key2", { value: "fetched" }, { since });
          });
          expect(t.get("key1")).toEqual({ value: "renamed" });
          expect(t.get("key2")).toEqual({ value: "fetched" });
        });

        it("should skip a deleted key", () => {
          const t = table();
          t.set("key1", { value: "original" });
          t.delete("key1");
          t.ingest("key1", { value: "old" });
          expect(t.get("key1")).toBeUndefined();
        });

        it("should leave an existing value untouched under if-absent mode", () => {
          const t = new query.Table<string, Value>({
            ...TABLE_PARAMS,
            hydrate: "if-absent",
          });
          t.set("key1", { value: "original" });
          t.ingest("key1", { value: "replacement" });
          expect(t.get("key1")).toEqual({ value: "original" });
        });
      });
    });

    describe("Rollback Functionality", () => {
      describe("Set Rollback", () => {
        it("should rollback a set operation for new entry", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const rollback = table.set("key1", "value1");
          expect(table.get("key1")).toBe("value1");

          rollback();
          expect(table.get("key1")).toBeUndefined();
        });

        it("should rollback a set operation for existing entry", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          table.set("key1", "initial");
          const rollback = table.set("key1", "updated");
          expect(table.get("key1")).toBe("updated");

          rollback();
          expect(table.get("key1")).toBe("initial");
        });

        it("should rollback multiple set operations", () => {
          interface KeyedString extends record.Keyed<string> {
            key: string;
            value: string;
          }
          const table = new query.Table<string, KeyedString>(TABLE_PARAMS);
          const rollback = table.set([
            { key: "key1", value: "value1" },
            { key: "key2", value: "value2" },
            { key: "key3", value: "value3" },
          ]);

          expect(table.get("key1")).toEqual({ key: "key1", value: "value1" });
          expect(table.get("key2")).toEqual({ key: "key2", value: "value2" });
          expect(table.get("key3")).toEqual({ key: "key3", value: "value3" });

          rollback();
          expect(table.get("key1")).toBeUndefined();
          expect(table.get("key2")).toBeUndefined();
          expect(table.get("key3")).toBeUndefined();
        });

        it("should rollback a single keyed value set operation", () => {
          interface KeyedString extends record.Keyed<string> {
            key: string;
            value: string;
          }
          const table = new query.Table<string, KeyedString>(TABLE_PARAMS);

          const item: KeyedString = { key: "key1", value: "value1" };
          const rollback = table.set([item]);

          expect(table.get("key1")).toEqual({ key: "key1", value: "value1" });

          rollback();
          expect(table.get("key1")).toBeUndefined();
        });

        it("should rollback update of existing entry using keyed value", () => {
          interface KeyedString extends record.Keyed<string> {
            key: string;
            value: string;
          }
          const table = new query.Table<string, KeyedString>(TABLE_PARAMS);

          table.set([{ key: "key1", value: "initial" }]);
          const rollback = table.set([{ key: "key1", value: "updated" }]);

          expect(table.get("key1")).toEqual({ key: "key1", value: "updated" });

          rollback();
          expect(table.get("key1")).toEqual({ key: "key1", value: "initial" });
        });

        it("should notify subscribers of a delete when rolling back new entry", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const listener = vi.fn();

          table.subscribe(listener);
          const rollback = table.set("key1", "value1");
          expect(listener).not.toHaveBeenCalledWith({
            variant: "delete",
            key: "key1",
          });

          rollback();
          expect(listener).toHaveBeenCalledWith({ variant: "delete", key: "key1" });
        });

        it("should notify subscribers of a set when rolling back updated entry", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const listener = vi.fn();

          table.set("key1", "initial");
          table.subscribe(listener);
          const rollback = table.set("key1", "updated");
          expect(listener).toHaveBeenCalledWith({
            variant: "set",
            key: "key1",
            value: "updated",
            origin: "local",
          });

          listener.mockClear();
          rollback();
          expect(listener).toHaveBeenCalledWith({
            variant: "set",
            key: "key1",
            value: "initial",
            origin: "local",
          });
        });
      });

      describe("Delete Rollback", () => {
        it("should rollback a delete operation", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          table.set("key1", "value1");
          const rollback = table.delete("key1");
          expect(table.get("key1")).toBeUndefined();

          rollback();
          expect(table.get("key1")).toBe("value1");
        });

        it("should rollback multiple delete operations", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          table.set("key1", "value1");
          table.set("key2", "value2");
          table.set("key3", "value3");

          const rollback = table.delete(["key1", "key3"]);
          expect(table.get("key1")).toBeUndefined();
          expect(table.get("key2")).toBe("value2");
          expect(table.get("key3")).toBeUndefined();

          rollback();
          expect(table.get("key1")).toBe("value1");
          expect(table.get("key2")).toBe("value2");
          expect(table.get("key3")).toBe("value3");
        });

        it("should rollback filter-based delete", () => {
          const table = new query.Table<string, number>(TABLE_PARAMS);
          table.set("a", 1);
          table.set("b", 2);
          table.set("c", 3);
          table.set("d", 4);

          const rollback = table.delete((value) => value % 2 === 0);
          expect(table.get("a")).toBe(1);
          expect(table.get("b")).toBeUndefined();
          expect(table.get("c")).toBe(3);
          expect(table.get("d")).toBeUndefined();

          rollback();
          expect(table.get("a")).toBe(1);
          expect(table.get("b")).toBe(2);
          expect(table.get("c")).toBe(3);
          expect(table.get("d")).toBe(4);
        });

        it("should notify subscribers of a set when rolling back delete", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const listener = vi.fn();

          table.set("key1", "value1");
          table.subscribe(listener);
          const rollback = table.delete("key1");
          expect(setEvents(listener)).toHaveLength(0);

          rollback();
          expect(listener).toHaveBeenCalledWith({
            variant: "set",
            key: "key1",
            value: "value1",
            origin: "local",
            added: true,
          });
        });
      });

      describe("Complex Rollback Scenarios", () => {
        it("should handle nested rollbacks", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const rollback1 = table.set("key1", "value1");
          const rollback2 = table.set("key1", "value2");
          const rollback3 = table.delete("key1");

          expect(table.get("key1")).toBeUndefined();

          rollback3();
          expect(table.get("key1")).toBe("value2");

          rollback2();
          expect(table.get("key1")).toBe("value1");

          rollback1();
          expect(table.get("key1")).toBeUndefined();
        });

        it("should handle rollback of no-op operations", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);

          table.set("key1", "value1");
          const rollback = table.set("key1", "value1");

          expect(() => rollback()).not.toThrow();
          expect(table.get("key1")).toBe("value1");
        });

        it("should handle rollback of delete on non-existent keys", () => {
          const table = new query.Table<string, string>(TABLE_PARAMS);
          const rollback = table.delete("nonexistent");

          expect(() => rollback()).not.toThrow();
          expect(table.get("nonexistent")).toBeUndefined();
        });
      });
    });

    describe("Delete", () => {
      it("should delete an entry", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        expect(table.get("key1")).toBe("value1");

        table.delete("key1");
        expect(table.get("key1")).toBeUndefined();
      });

      it("should handle deleting non-existent keys", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        expect(() => table.delete("nonexistent")).not.toThrow();
      });

      it("should delete entries using a filter function", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);
        table.set("d", 4);
        table.set("e", 5);

        table.delete((value) => value % 2 === 0);

        expect(table.get("a")).toBe(1);
        expect(table.get("b")).toBeUndefined();
        expect(table.get("c")).toBe(3);
        expect(table.get("d")).toBeUndefined();
        expect(table.get("e")).toBe(5);
      });

      it("should delete entries using a filter with key parameter", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("test1", "test1");
        table.set("test2", "test2");

        table.delete((_, key) => key.startsWith("key"));

        expect(table.get("key1")).toBeUndefined();
        expect(table.get("key2")).toBeUndefined();
        expect(table.get("test1")).toBe("test1");
        expect(table.get("test2")).toBe("test2");
      });

      it("should delete complex objects using filter", () => {
        interface User {
          id: string;
          name: string;
          age: number;
        }

        const table = new query.Table<string, User>(TABLE_PARAMS);

        table.set("user1", { id: "1", name: "Alice", age: 25 });
        table.set("user2", { id: "2", name: "Bob", age: 35 });
        table.set("user3", { id: "3", name: "Charlie", age: 30 });
        table.set("user4", { id: "4", name: "David", age: 40 });

        table.delete((user) => user.age >= 35);

        expect(table.get("user1")).toEqual({ id: "1", name: "Alice", age: 25 });
        expect(table.get("user2")).toBeUndefined();
        expect(table.get("user3")).toEqual({ id: "3", name: "Charlie", age: 30 });
        expect(table.get("user4")).toBeUndefined();
      });

      it("should delete nothing when filter matches no entries", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);

        table.delete((value) => value > 10);

        expect(table.get("a")).toBe(1);
        expect(table.get("b")).toBe(2);
        expect(table.get("c")).toBe(3);
      });

      it("should delete all entries when filter matches all", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);

        table.delete(() => true);

        expect(table.get("a")).toBeUndefined();
        expect(table.get("b")).toBeUndefined();
        expect(table.get("c")).toBeUndefined();
        expect(table.get()).toEqual([]);
      });

      it("should combine filter with value and key checks", () => {
        const table = new query.Table<string, { value: number; active: boolean }>({
          ...TABLE_PARAMS,
        });

        table.set("item1", { value: 10, active: true });
        table.set("item2", { value: 20, active: false });
        table.set("special1", { value: 30, active: true });
        table.set("special2", { value: 40, active: false });

        table.delete((obj, key) => key.startsWith("special") && !obj.active);

        expect(table.get("item1")).toEqual({ value: 10, active: true });
        expect(table.get("item2")).toEqual({ value: 20, active: false });
        expect(table.get("special1")).toEqual({ value: 30, active: true });
        expect(table.get("special2")).toBeUndefined();
      });
    });

    describe("Get All", () => {
      it("should return empty array when table is empty", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        expect(table.get()).toEqual([]);
      });

      it("should return all values in the table", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key3", "value3");

        const values = table.get();
        expect(values).toHaveLength(3);
        expect(values).toContain("value1");
        expect(values).toContain("value2");
        expect(values).toContain("value3");
      });

      it("should return values after deletions", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key3", "value3");
        table.delete("key2");

        const values = table.get();
        expect(values).toHaveLength(2);
        expect(values).toContain("value1");
        expect(values).toContain("value3");
        expect(values).not.toContain("value2");
      });

      it("should return values after updates", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key1", "updated1");

        const values = table.get();
        expect(values).toHaveLength(2);
        expect(values).toContain("updated1");
        expect(values).toContain("value2");
        expect(values).not.toContain("value1");
      });

      it("should work with complex object types", () => {
        interface User {
          id: string;
          name: string;
          age: number;
        }

        const table = new query.Table<string, User>(TABLE_PARAMS);
        const user1: User = { id: "1", name: "John", age: 30 };
        const user2: User = { id: "2", name: "Jane", age: 25 };
        const user3: User = { id: "3", name: "Bob", age: 35 };

        table.set("user1", user1);
        table.set("user2", user2);
        table.set("user3", user3);

        const users = table.get();
        expect(users).toHaveLength(3);
        expect(users).toContainEqual(user1);
        expect(users).toContainEqual(user2);
        expect(users).toContainEqual(user3);
      });

      it("should return values after bulk set operations", () => {
        const table = new query.Table<string, { key: string; value: string }>({
          ...TABLE_PARAMS,
        });

        const items = [
          { key: "key1", value: "value1" },
          { key: "key2", value: "value2" },
          { key: "key3", value: "value3" },
        ];

        table.set(items);

        const values = table.get();
        expect(values).toHaveLength(3);
        expect(values).toContainEqual({ key: "key1", value: "value1" });
        expect(values).toContainEqual({ key: "key2", value: "value2" });
        expect(values).toContainEqual({ key: "key3", value: "value3" });
      });

      it("should return values after bulk delete operations", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key3", "value3");
        table.set("key4", "value4");

        table.delete(["key2", "key3"]);

        const values = table.get();
        expect(values).toHaveLength(2);
        expect(values).toContain("value1");
        expect(values).toContain("value4");
      });

      it("should work with number keys", () => {
        const table = new query.Table<number, string>(TABLE_PARAMS);
        table.set(1, "value1");
        table.set(2, "value2");
        table.set(3, "value3");

        const values = table.get();
        expect(values).toHaveLength(3);
        expect(values).toContain("value1");
        expect(values).toContain("value2");
        expect(values).toContain("value3");
      });

      it("should handle mixed operations correctly", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);

        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);
        table.delete("b");
        table.set("d", 4);
        table.set("a", 10);

        const values = table.get();
        expect(values).toHaveLength(3);
        expect(values).toContain(10);
        expect(values).toContain(3);
        expect(values).toContain(4);
        expect(values).not.toContain(1);
        expect(values).not.toContain(2);
      });

      it("should return independent arrays on each call", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        table.set("key1", "value1");
        table.set("key2", "value2");

        const list1 = table.get();
        const list2 = table.get();

        expect(list1).not.toBe(list2);
        expect(list1).toEqual(list2);

        list1.push("extra");
        expect(list1).toHaveLength(3);
        expect(list2).toHaveLength(2);
        expect(table.get()).toHaveLength(2);
      });

      it("should preserve values with equal function check", () => {
        const equalFunc = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();
        const table = new query.Table<string, string>({
          ...TABLE_PARAMS,
          equal: equalFunc,
        });

        table.set("key1", "Value1");
        table.set("key2", "Value2");
        table.set("key1", "VALUE1");

        const values = table.get();
        expect(values).toHaveLength(2);
        expect(values).toContain("Value1");
        expect(values).toContain("Value2");
      });
    });
  });

  describe("Subscriptions", () => {
    describe("per-event equivalence", () => {
      // The differential oracle for batched delivery: a multi-record write
      // must hand per-event subscribers the same event sequence, and leave the
      // same entries and tombstones, as the equivalent sequence of single writes.
      it("delivers the same event sequence for a bulk set as for sequential sets", () => {
        interface Entry {
          key: string;
          value: number;
        }
        const bulk = new query.Table<string, Entry>(TABLE_PARAMS);
        const sequential = new query.Table<string, Entry>(TABLE_PARAMS);
        const bulkEvents: unknown[] = [];
        const seqEvents: unknown[] = [];
        bulk.subscribe((event) => bulkEvents.push(event));
        sequential.subscribe((event) => seqEvents.push(event));
        const entries: Entry[] = [
          { key: "a", value: 1 },
          { key: "b", value: 2 },
          { key: "a", value: 3 },
        ];
        bulk.set(entries);
        entries.forEach((entry) => sequential.set(entry.key, entry));
        expect(bulkEvents).toEqual(seqEvents);
        expect(bulk.get()).toEqual(sequential.get());
      });

      it("delivers the same event sequence when a bulk set rolls back", () => {
        interface Entry {
          key: string;
          value: number;
        }
        const table = new query.Table<string, Entry>(TABLE_PARAMS);
        table.set("a", { key: "a", value: 0 });
        const events: unknown[] = [];
        table.subscribe((event) => events.push(event));
        const rollback = table.set([
          { key: "a", value: 1 },
          { key: "b", value: 2 },
        ]);
        events.length = 0;
        rollback();
        expect(events).toEqual([
          { variant: "delete", key: "b" },
          { variant: "set", key: "a", value: { key: "a", value: 0 }, origin: "local" },
        ]);
        expect(table.get("a")).toEqual({ key: "a", value: 0 });
        expect(table.get("b")).toBeUndefined();
      });
    });

    describe("Set Events", () => {
      it("should notify subscribers when a value is set", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener = vi.fn();

        table.subscribe(listener);
        table.set("key1", "value1");

        expect(listener).toHaveBeenCalledWith({
          variant: "set",
          key: "key1",
          value: "value1",
          origin: "local",
          added: true,
        });
      });

      it("should notify only for specific key when key filter is provided", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener1 = vi.fn();
        const listener2 = vi.fn();

        table.subscribe(listener1, "key1");
        table.subscribe(listener2, "key2");

        table.set("key1", "value1");
        expect(listener1).toHaveBeenCalledWith({
          variant: "set",
          key: "key1",
          value: "value1",
          origin: "local",
          added: true,
        });
        expect(listener2).not.toHaveBeenCalled();

        table.set("key2", "value2");
        expect(listener2).toHaveBeenCalledWith({
          variant: "set",
          key: "key2",
          value: "value2",
          origin: "local",
          added: true,
        });
        expect(listener1).toHaveBeenCalledTimes(1);
      });

      it("should remove subscriber when destructor is called", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener = vi.fn();

        const destructor = table.subscribe(listener);
        table.set("key1", "value1");
        expect(listener).toHaveBeenCalledTimes(1);

        destructor();
        table.set("key2", "value2");
        expect(listener).toHaveBeenCalledTimes(1);
      });

      it("should notify every subscriber on a set", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener1 = vi.fn();
        const listener2 = vi.fn();

        table.subscribe(listener1);
        table.subscribe(listener2);

        table.set("key1", "value1");

        const event = {
          variant: "set",
          key: "key1",
          value: "value1",
          origin: "local",
          added: true,
        };
        expect(listener1).toHaveBeenCalledWith(event);
        expect(listener2).toHaveBeenCalledWith(event);
      });

      it("should notify subscribers for every value in a multi-value set", () => {
        const table = new query.Table<string, record.Keyed<string>>({
          ...TABLE_PARAMS,
        });
        const listener = vi.fn();
        const keyed = vi.fn();
        table.subscribe(listener);
        table.subscribe(keyed, "key1");
        table.set([{ key: "key1" }, { key: "key2" }]);
        expect(listener).toHaveBeenCalledTimes(2);
        expect(keyed).toHaveBeenCalledTimes(1);
        expect(keyed).toHaveBeenCalledWith({
          variant: "set",
          key: "key1",
          value: { key: "key1" },
          origin: "local",
          added: true,
        });
      });

      it("should call the error sink when a subscriber throws", () => {
        const onError = vi.fn();
        const table = new query.Table<string, string>({ name: "documents", onError });
        const error = new Error("Listener error");
        const listener = vi.fn(() => {
          throw error;
        });

        table.subscribe(listener);
        table.set("key1", "value1");

        expect(onError).toHaveBeenCalledTimes(1);
        const reported: unknown = onError.mock.calls[0][0];
        if (!InternalError.matchExact(reported))
          throw new Error("not an InternalError");
        expect(reported.message).toBe("Failed to show a change");
        expect(reported.subject).toBe("Documents");
        expect(reported.description).toBe(
          "Views of documents may not show the latest data. Reload the window to " +
            "refresh them.",
        );
        expect(reported.cause).toBe(error);
      });

      it("should continue notifying other subscribers when one throws", () => {
        const onError = vi.fn();
        const table = new query.Table<string, string>({ name: "documents", onError });
        const listener1 = vi.fn(() => {
          throw new Error("First listener error");
        });
        const listener2 = vi.fn();
        const listener3 = vi.fn();

        table.subscribe(listener1);
        table.subscribe(listener2);
        table.subscribe(listener3);

        table.set("key1", "value1");

        const event = {
          variant: "set",
          key: "key1",
          value: "value1",
          origin: "local",
          added: true,
        };
        expect(listener1).toHaveBeenCalledWith(event);
        expect(listener2).toHaveBeenCalledWith(event);
        expect(listener3).toHaveBeenCalledWith(event);
        expect(onError).toHaveBeenCalledTimes(1);
      });

      it("should handle errors from multiple subscribers", () => {
        const onError = vi.fn();
        const table = new query.Table<string, string>({ name: "documents", onError });
        const listener1 = vi.fn(() => {
          throw new Error("First error");
        });
        const listener2 = vi.fn(() => {
          throw new Error("Second error");
        });
        const listener3 = vi.fn();

        table.subscribe(listener1);
        table.subscribe(listener2);
        table.subscribe(listener3);

        table.set("key1", "value1");

        expect(listener3).toHaveBeenCalledWith({
          variant: "set",
          key: "key1",
          value: "value1",
          origin: "local",
          added: true,
        });
        expect(onError).toHaveBeenCalledTimes(2);
      });
    });

    describe("Delete Events", () => {
      it("should notify subscribers when a value is deleted", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener = vi.fn();

        table.subscribe(listener);
        table.set("key1", "value1");
        table.delete("key1");

        expect(listener).toHaveBeenCalledWith({ variant: "delete", key: "key1" });
      });

      it("should notify only for specific key when key filter is provided", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener1 = vi.fn();
        const listener2 = vi.fn();

        table.set("key1", "value1");
        table.set("key2", "value2");

        table.subscribe(listener1, "key1");
        table.subscribe(listener2, "key2");

        table.delete("key1");
        expect(listener1).toHaveBeenCalledWith({ variant: "delete", key: "key1" });
        expect(listener2).not.toHaveBeenCalled();

        table.delete("key2");
        expect(listener2).toHaveBeenCalledWith({ variant: "delete", key: "key2" });
        expect(listener1).toHaveBeenCalledTimes(1);
      });

      it("should remove subscriber when destructor is called", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const listener = vi.fn();

        table.set("key1", "value1");
        table.set("key2", "value2");
        const destructor = table.subscribe(listener);
        table.delete("key1");
        expect(listener).toHaveBeenCalledTimes(1);

        destructor();
        table.delete("key2");
        expect(listener).toHaveBeenCalledTimes(1);
      });

      it("should call the error sink when a subscriber throws on delete", () => {
        const onError = vi.fn();
        const table = new query.Table<string, string>({ name: "documents", onError });
        const error = new Error("Delete listener error");
        table.set("key1", "value1");
        const listener = vi.fn((event: query.TableEvent<string, string>) => {
          if (event.variant === "delete") throw error;
        });

        table.subscribe(listener);
        table.delete("key1");

        expect(onError).toHaveBeenCalledTimes(1);
        const reported = onError.mock.calls[0][0] as Error;
        expect(reported.message).toBe("Failed to show a change");
        expect(reported.cause).toBe(error);
      });

      it("should continue notifying other subscribers when one throws", () => {
        const onError = vi.fn();
        const table = new query.Table<string, string>({ name: "documents", onError });
        table.set("key1", "value1");
        const listener1 = vi.fn((event: query.TableEvent<string, string>) => {
          if (event.variant === "delete") throw new Error("First delete error");
        });
        const listener2 = vi.fn();
        const listener3 = vi.fn();

        table.subscribe(listener1);
        table.subscribe(listener2);
        table.subscribe(listener3);

        table.delete("key1");

        const event = { variant: "delete", key: "key1" };
        expect(listener1).toHaveBeenCalledWith(event);
        expect(listener2).toHaveBeenCalledWith(event);
        expect(listener3).toHaveBeenCalledWith(event);
        expect(onError).toHaveBeenCalledTimes(1);
      });

      it("should notify subscribers for each item deleted by filter", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        const listener = vi.fn();

        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);
        table.set("d", 4);
        table.subscribe(listener);

        table.delete((value) => value % 2 === 0);

        expect(listener).toHaveBeenCalledTimes(2);
        expect(listener).toHaveBeenCalledWith({ variant: "delete", key: "b" });
        expect(listener).toHaveBeenCalledWith({ variant: "delete", key: "d" });
      });

      it("should notify key-specific subscribers only for matching filtered deletes", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        const listenerA = vi.fn();
        const listenerB = vi.fn();
        const listenerC = vi.fn();

        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);

        table.subscribe(listenerA, "a");
        table.subscribe(listenerB, "b");
        table.subscribe(listenerC, "c");

        table.delete((value) => value === 2);

        expect(listenerA).not.toHaveBeenCalled();
        expect(listenerB).toHaveBeenCalledWith({ variant: "delete", key: "b" });
        expect(listenerC).not.toHaveBeenCalled();
      });

      it("should not notify any subscribers when filter matches nothing", () => {
        const table = new query.Table<string, number>(TABLE_PARAMS);
        const listener = vi.fn();

        table.set("a", 1);
        table.set("b", 2);
        table.set("c", 3);
        table.subscribe(listener);

        table.delete((value) => value > 10);

        expect(listener).not.toHaveBeenCalled();
      });

      it("should handle filter delete with mixed subscriber types", () => {
        const table = new query.Table<string, string>(TABLE_PARAMS);
        const globalListener = vi.fn();
        const specificListener = vi.fn();

        table.set("key1", "value1");
        table.set("key2", "value2");
        table.set("key3", "value3");

        table.subscribe(globalListener);
        table.subscribe(specificListener, "key2");

        table.delete((_, key) => key !== "key1");

        expect(globalListener).toHaveBeenCalledTimes(2);
        expect(globalListener).toHaveBeenCalledWith({
          variant: "delete",
          key: "key2",
        });
        expect(globalListener).toHaveBeenCalledWith({
          variant: "delete",
          key: "key3",
        });
        expect(specificListener).toHaveBeenCalledTimes(1);
        expect(specificListener).toHaveBeenCalledWith({
          variant: "delete",
          key: "key2",
        });
      });
    });

    describe("version", () => {
      it("should move on every set, delete, and reset", () => {
        const table = new query.Table<string, { name: string }>(TABLE_PARAMS);
        const versions = [table.version()];
        table.set("key1", { name: "a" });
        versions.push(table.version());
        table.delete("key1");
        versions.push(table.version());
        table.reset();
        versions.push(table.version());
        expect(new Set(versions).size).toBe(4);
      });

      it("should not move when the set value deep-equals the entry", () => {
        const table = new query.Table<string, { name: string }>(TABLE_PARAMS);
        table.set("key1", { name: "a" });
        const version = table.version();
        table.set("key1", { name: "a" });
        expect(table.version()).toBe(version);
      });

      it("should move when a fetch ingests a new record", () => {
        const table = new query.Table<string, { name: string }>(TABLE_PARAMS);
        const version = table.version();
        table.ingest("key1", { name: "a" });
        expect(table.version()).not.toBe(version);
      });
    });

    describe("Equality Silencing", () => {
      it("should not notify subscribers when the set value deep-equals the entry", () => {
        const table = new query.Table<string, { name: string }>(TABLE_PARAMS);
        const listener = vi.fn();

        table.subscribe(listener);
        table.set("key1", { name: "a" });
        expect(listener).toHaveBeenCalledTimes(1);

        table.set("key1", { name: "a" });
        expect(listener).toHaveBeenCalledTimes(1);
      });

      it("should notify subscribers when the set value differs", () => {
        const table = new query.Table<string, { name: string }>(TABLE_PARAMS);
        const listener = vi.fn();

        table.set("key1", { name: "a" });
        table.subscribe(listener);
        table.set("key1", { name: "b" });

        expect(listener).toHaveBeenCalledWith({
          variant: "set",
          key: "key1",
          value: { name: "b" },
          origin: "local",
        });
      });

      it("should respect a custom equal override", () => {
        const table = new query.Table<string, string>({
          ...TABLE_PARAMS,
          equal: (a, b) => a.toLowerCase() === b.toLowerCase(),
        });
        const listener = vi.fn();

        table.subscribe(listener);
        table.set("key1", "Value");
        table.set("key1", "VALUE");
        expect(listener).toHaveBeenCalledTimes(1);

        table.set("key1", "other");
        expect(listener).toHaveBeenCalledTimes(2);
      });

      it("should silence equal-value multi-set entries individually", () => {
        interface KeyedValue extends record.Keyed<string> {
          key: string;
          value: string;
        }
        const table = new query.Table<string, KeyedValue>(TABLE_PARAMS);
        const listener = vi.fn();

        table.set([{ key: "key1", value: "a" }]);
        table.subscribe(listener);
        table.set([
          { key: "key1", value: "a" },
          { key: "key2", value: "b" },
        ]);

        expect(listener).toHaveBeenCalledTimes(1);
        expect(listener).toHaveBeenCalledWith({
          variant: "set",
          key: "key2",
          value: { key: "key2", value: "b" },
          origin: "local",
          added: true,
        });
      });
    });
  });

  describe("Advanced Features", () => {
    describe("Complex State Types", () => {
      interface User {
        id: string;
        name: string;
        age: number;
      }

      it("should handle object state", () => {
        const table = new query.Table<string, User>(TABLE_PARAMS);
        const user: User = { id: "1", name: "John", age: 30 };

        table.set("user1", user);
        expect(table.get("user1")).toEqual(user);
      });

      it("should update nested properties with setter function", () => {
        const table = new query.Table<string, User>(TABLE_PARAMS);
        const user: User = { id: "1", name: "John", age: 30 };

        table.set("user1", user);
        table.set("user1", (prev) => prev && { ...prev, age: 31 });

        const updated = table.get("user1");
        expect(updated?.age).toBe(31);
        expect(updated?.name).toBe("John");
      });
    });

    describe("partialUpdate", () => {
      interface User {
        id: string;
        name: string;
        age: number;
      }

      it("should merge the partial into the existing entry", () => {
        const table = new query.Table<string, User>(TABLE_PARAMS);
        table.set("user1", { id: "1", name: "John", age: 30 });
        query.partialUpdate(table, "user1", { age: 31 });
        expect(table.get("user1")).toEqual({ id: "1", name: "John", age: 31 });
      });

      it("should be a no-op when the entry is absent", () => {
        const table = new query.Table<string, User>(TABLE_PARAMS);
        query.partialUpdate(table, "missing", { age: 31 });
        expect(table.get("missing")).toBeUndefined();
      });

      it("should return a rollback that restores the prior value", () => {
        const table = new query.Table<string, User>(TABLE_PARAMS);
        table.set("user1", { id: "1", name: "John", age: 30 });
        const rollback = query.partialUpdate(table, "user1", { age: 31 });
        rollback();
        expect(table.get("user1")).toEqual({ id: "1", name: "John", age: 30 });
      });
    });

    describe("Table Independence", () => {
      it("keeps entries isolated between separate tables", () => {
        const table1 = new query.Table<string, record.Keyed<string>>({
          ...TABLE_PARAMS,
        });
        const table2 = new query.Table<string, record.Keyed<string>>({
          ...TABLE_PARAMS,
        });

        table1.set([{ key: "key1" }]);
        table2.set([{ key: "key2" }]);

        expect(table1.get("key1")).toEqual({ key: "key1" });
        expect(table1.get("key2")).toBeUndefined();
        expect(table2.get("key2")).toEqual({ key: "key2" });
      });
    });
  });

  describe("retrieve", () => {
    interface Item extends record.Keyed<string> {
      key: string;
      name: string;
    }
    const item = (key: string, name: string): Item => ({ key, name });
    const fetchTable = (
      fetch: (keys: string[]) => Promise<Item[]>,
      hydrate?: query.HydrateMode,
    ) => new query.Table<string, Item>({ ...TABLE_PARAMS, fetch, hydrate });

    it("should mark a fetched record new to the table as discovered", async () => {
      const fetch = vi.fn(async (keys: string[]) => keys.map((k) => item(k, "new")));
      const table = fetchTable(fetch);
      const listener = vi.fn();
      table.subscribe(listener);
      await table.retrieve(["a"]);
      expect(listener).toHaveBeenCalledExactlyOnceWith({
        variant: "set",
        key: "a",
        value: item("a", "new"),
        origin: "fetch",
        discovered: true,
        added: true,
      });
    });

    it("should count a refreshed record new to the table as a change", async () => {
      const fetch = vi.fn(async (keys: string[]) => keys.map((k) => item(k, "new")));
      const table = fetchTable(fetch);
      const listener = vi.fn();
      table.subscribe(listener);
      await table.retrieve(["a"], { refresh: true });
      expect(listener).toHaveBeenCalledExactlyOnceWith({
        variant: "set",
        key: "a",
        value: item("a", "new"),
        origin: "fetch",
        added: true,
      });
    });

    it("should serve cached entries without touching the fetch", async () => {
      const fetch = vi.fn(async () => []);
      const table = fetchTable(fetch);
      table.set([item("a", "one"), item("b", "two")]);
      const results = await table.retrieve(["a", "b"]);
      expect(results.map((i) => i.name)).toEqual(["one", "two"]);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should fetch only the missing keys and hydrate them", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((k) => item(k, `${k}-fetched`)),
      );
      const table = fetchTable(fetch);
      table.set([item("a", "cached")]);
      const results = await table.retrieve(["a", "b"]);
      expect(fetch).toHaveBeenCalledWith(["b"]);
      expect(results.map((i) => i.name)).toEqual(["cached", "b-fetched"]);
      expect(table.get("b")).toEqual(item("b", "b-fetched"));
    });

    it("should return entries in input key order", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        [...keys].reverse().map((k) => item(k, k)),
      );
      const table = fetchTable(fetch);
      const results = await table.retrieve(["c", "a", "b"]);
      expect(results.map((i) => i.key)).toEqual(["c", "a", "b"]);
    });

    it("should deduplicate repeated keys", async () => {
      const fetch = async (keys: string[]) => keys.map((k) => item(k, k));
      const table = fetchTable(fetch);
      const results = await table.retrieve(["a", "b", "a", "b", "a"]);
      expect(results.map((i) => i.key)).toEqual(["a", "b"]);
    });

    it("should omit keys the fetch does not return", async () => {
      const fetch = async (keys: string[]) =>
        keys.filter((k) => k !== "gone").map((k) => item(k, k));
      const table = fetchTable(fetch);
      const results = await table.retrieve(["a", "gone", "b"]);
      expect(results.map((i) => i.key)).toEqual(["a", "b"]);
    });

    it("should refetch every key with refresh, overwriting cached entries", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((k) => item(k, `${k}-fresh`)),
      );
      const table = fetchTable(fetch);
      table.set([item("a", "stale")]);
      const results = await table.retrieve(["a"], { refresh: true });
      expect(fetch).toHaveBeenCalledWith(["a"]);
      expect(results).toEqual([item("a", "a-fresh")]);
    });

    it("should refetch per caller when a strict fetch rejects the shared batch", async () => {
      const fetch = vi.fn(async (keys: string[]) => {
        if (keys.includes("gone")) throw new NotFoundError("gone");
        return keys.map((k) => item(k, k));
      });
      const table = fetchTable(fetch);
      const [a, gone] = await Promise.allSettled([
        table.retrieve(["a"]),
        table.retrieve(["gone"]),
      ]);
      expect(a).toEqual({ status: "fulfilled", value: [item("a", "a")] });
      expect(gone.status).toEqual("rejected");
      if (gone.status === "rejected")
        expect(NotFoundError.matches(gone.reason)).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("should refetch per caller when a denied key rejects the shared batch", async () => {
      const fetch = vi.fn(async (keys: string[]) => {
        if (keys.includes("denied")) throw new AccessDeniedError("denied");
        return keys.map((k) => item(k, k));
      });
      const table = fetchTable(fetch);
      const [a, denied] = await Promise.allSettled([
        table.retrieve(["a"]),
        table.retrieve(["denied"]),
      ]);
      expect(a).toEqual({ status: "fulfilled", value: [item("a", "a")] });
      expect(denied.status).toEqual("rejected");
      if (denied.status === "rejected")
        expect(AccessDeniedError.matches(denied.reason)).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(3);
    });

    it("should reject a lone strict retrieve with the fetch error", async () => {
      const fetch = vi.fn(async (keys: string[]): Promise<Item[]> => {
        throw new NotFoundError(keys.join(","));
      });
      const table = fetchTable(fetch);
      await expect(table.retrieve(["a", "gone"])).rejects.toThrow(NotFoundError);
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should tombstone a refreshed key the fetch omits", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.filter((k) => k !== "gone").map((k) => item(k, `${k}-fresh`)),
      );
      const table = fetchTable(fetch);
      table.set([item("a", "stale"), item("gone", "stale")]);
      const results = await table.retrieve(["a", "gone"], { refresh: true });
      expect(results).toEqual([item("a", "a-fresh")]);
      expect(table.get("gone")).toBeUndefined();
      expect(table.getTombstone("gone")?.corpse).toEqual(item("gone", "stale"));
    });

    it("should not clobber existing entries under if-absent hydration", async () => {
      const fetch = async (keys: string[]) => keys.map((k) => item(k, `${k}-fetched`));
      const table = fetchTable(fetch, "if-absent");
      table.set([item("a", "local-edit")]);
      // "a" is cached so only "b" is fetched; a second call that force-misses
      // shows if-absent leaving the local entry alone.
      await table.retrieve(["a", "b"]);
      expect(table.get("a")).toEqual(item("a", "local-edit"));
      expect(table.get("b")).toEqual(item("b", "b-fetched"));
    });

    it("should serve cached entries only when the table has no fetch", async () => {
      const table = new query.Table<string, Item>(TABLE_PARAMS);
      table.set([item("a", "one")]);
      const results = await table.retrieve(["a", "missing"]);
      expect(results.map((i) => i.key)).toEqual(["a"]);
    });

    it("should discard fetched entries when the table resets mid-fetch", async () => {
      let release: (items: Item[]) => void = () => {};
      const fetch = vi.fn(
        async () => await new Promise<Item[]>((resolve) => (release = resolve)),
      );
      const table = fetchTable(fetch);
      const pending = table.retrieve(["a"]);
      await expect.poll(() => fetch).toHaveBeenCalled();
      table.reset();
      release([item("a", "old-cluster")]);
      const results = await pending;
      expect(results).toEqual([]);
      expect(table.get("a")).toBeUndefined();
      expect(table.status("a")).toBe("unknown");
    });

    it("should coalesce concurrent retrieves into one fetch", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.filter((k) => k !== "gone").map((k) => item(k, k)),
      );
      const table = fetchTable(fetch);
      const [a, b] = await Promise.all([
        table.retrieve(["a", "gone"]),
        table.retrieve(["b", "c"]),
      ]);
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(fetch).toHaveBeenCalledWith(["a", "gone", "b", "c"]);
      expect(a.map((i) => i.key)).toEqual(["a"]);
      expect(b.map((i) => i.key)).toEqual(["b", "c"]);
    });

    it("should fetch even while joins keep arriving", async () => {
      const fetch = vi.fn(async (keys: string[]) => keys.map((k) => item(k, k)));
      const table = new query.Table<string, Item>({
        ...TABLE_PARAMS,
        fetch,
        fetchDebounce: TimeSpan.milliseconds(30),
      });
      const pending = [table.retrieve(["k0"])];
      for (let i = 1; i <= 5; i++) {
        await sleep.sleep(TimeSpan.milliseconds(10));
        pending.push(table.retrieve([`k${i}`]));
      }
      // A timer reset by each join would still be pending here.
      expect(fetch).toHaveBeenCalled();
      await Promise.all(pending);
    });

    it("should reject every retrieve in a failed window and refetch on the next call", async () => {
      const fetch = vi.fn(async (keys: string[]) => {
        if (fetch.mock.calls.length === 1) throw new Error("transport exploded");
        return keys.map((k) => item(k, k));
      });
      const table = fetchTable(fetch);
      const [a, b] = await Promise.allSettled([
        table.retrieve(["a"]),
        table.retrieve(["b"]),
      ]);
      expect(a.status).toEqual("rejected");
      expect(b.status).toEqual("rejected");
      const res = await table.retrieve(["a"]);
      expect(res).toEqual([item("a", "a")]);
      expect(fetch).toHaveBeenCalledTimes(2);
    });

    it("should hydrate only the caller's own keys from a shared window", async () => {
      let release: (entries: Item[]) => void = () => {};
      let windowKeys: string[] = [];
      const fetch = vi.fn(async (keys: string[]) => {
        windowKeys = keys;
        return await new Promise<Item[]>((resolve) => (release = resolve));
      });
      const table = fetchTable(fetch, "if-absent");
      const a = table.retrieve(["x"], { refresh: true });
      const b = table.retrieve(["y"]);
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      // A local edit lands mid-fetch: the refresh caller must not clobber it
      // by setting the whole window's entries.
      table.set([item("y", "local-edit")]);
      release(windowKeys.map((k) => item(k, `${k}-fetched`)));
      await Promise.all([a, b]);
      expect(table.get("x")).toEqual(item("x", "x-fetched"));
      expect(table.get("y")).toEqual(item("y", "local-edit"));
    });

    const pendingFetch = () => {
      let release: (entries: Item[]) => void = () => {};
      const fetch = vi.fn(
        async () => await new Promise<Item[]>((resolve) => (release = resolve)),
      );
      return { fetch, release: (entries: Item[]) => release(entries) };
    };

    it("should keep a write that landed while the fetch was in flight", async () => {
      const { fetch, release } = pendingFetch();
      const table = fetchTable(fetch);
      table.set([item("a", "old")]);
      const pending = table.retrieve(["a"], { refresh: true });
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      table.set([item("a", "renamed")]);
      release([item("a", "old")]);
      await pending;
      expect(table.get("a")).toEqual(item("a", "renamed"));
    });

    it("should overwrite a write that landed before the fetch began", async () => {
      const { fetch, release } = pendingFetch();
      const table = fetchTable(fetch);
      table.set([item("a", "old")]);
      const pending = table.retrieve(["a"], { refresh: true });
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      release([item("a", "fresh")]);
      await pending;
      expect(table.get("a")).toEqual(item("a", "fresh"));
    });

    it("should not tombstone a key written while a refresh was in flight", async () => {
      const { fetch, release } = pendingFetch();
      const table = fetchTable(fetch);
      table.set([item("a", "old")]);
      const pending = table.retrieve(["a"], { refresh: true });
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      table.set([item("a", "recreated")]);
      release([]);
      await pending;
      expect(table.status("a")).toBe("present");
      expect(table.get("a")).toEqual(item("a", "recreated"));
    });

    it("should keep a write restored by a rolled back delete", async () => {
      const { fetch, release } = pendingFetch();
      const table = fetchTable(fetch);
      table.set([item("a", "old")]);
      const pending = table.retrieve(["a"], { refresh: true });
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      table.set([item("a", "renamed")]);
      table.delete("a")();
      release([item("a", "old")]);
      await pending;
      expect(table.get("a")).toEqual(item("a", "renamed"));
    });

    it("should skip ingesting entries written after the given stamp", async () => {
      const table = fetchTable(async () => []);
      await table.track(async (since) => {
        table.set([item("a", "renamed")]);
        table.ingest([item("a", "old"), item("b", "fetched")], { since });
      });
      expect(table.get("a")).toEqual(item("a", "renamed"));
      expect(table.get("b")).toEqual(item("b", "fetched"));
    });

    it("should skip ingesting every entry after a reset past the stamp", async () => {
      const table = fetchTable(async () => []);
      table.set([item("a", "old-cluster")]);
      await table.track(async (since) => {
        table.reset();
        table.ingest([item("a", "old-cluster"), item("b", "old-cluster")], { since });
      });
      expect(table.keys()).toEqual([]);
    });
  });
});

describe("renotify", () => {
  interface Counter extends record.Keyed<string> {
    key: string;
    n: number;
  }

  it("should send the shown value of the key as a set and count it as a change", () => {
    const table = new query.Table<string, Counter>(TABLE_PARAMS);
    table.set("a", { key: "a", n: 1 });
    const listener = vi.fn();
    table.subscribe(listener, "a");
    const before = table.version();
    table.renotify("a");
    expect(setEvents(listener)).toEqual([
      [{ variant: "set", key: "a", value: { key: "a", n: 1 }, origin: "local" }],
    ]);
    expect(table.version()).toBeGreaterThan(before);
  });

  it("should send nothing for a key that the table does not hold", () => {
    const table = new query.Table<string, Counter>(TABLE_PARAMS);
    const listener = vi.fn();
    table.subscribe(listener);
    const before = table.version();
    table.renotify("a");
    expect(listener).not.toHaveBeenCalled();
    expect(table.version()).toBe(before);
  });
});

describe("intercept", () => {
  interface Counter extends record.Keyed<string> {
    key: string;
    n: number;
  }
  type Counters = query.Table<string, Counter>;
  const counter = (n: number): Counter => ({ key: "a", n });

  // Keeps each base and shows what show returns, as the action controller does.
  const createOverlay = (show: (base: Counter) => Counter) => {
    const bases = new Map<string, Counter>();
    const interceptor: query.Interceptor<string, Counter> = {
      base: (key) => bases.get(key),
      apply: (key, value) => {
        bases.set(key, value);
        return show(value);
      },
      keys: () => bases.keys(),
    };
    return { bases, interceptor };
  };

  const newTable = (show: (base: Counter) => Counter) => {
    const table = new query.Table<string, Counter>(TABLE_PARAMS);
    const overlay = createOverlay(show);
    table.intercept(overlay.interceptor);
    return { table, bases: overlay.bases };
  };

  it.each([
    ["set", (t: Counters) => t.set("a", counter(1)), { origin: "local", added: true }],
    [
      "ingest",
      (t: Counters) => t.ingest(counter(1)),
      { origin: "fetch", discovered: true, added: true },
    ],
  ])(
    "should store and notify the value the interceptor shows on %s",
    (_, write, flags) => {
      const { table, bases } = newTable((b) => ({ ...b, n: b.n + 10 }));
      const listener = vi.fn();
      table.subscribe(listener);
      write(table);
      expect(bases.get("a")).toEqual(counter(1));
      expect(table.get("a")).toEqual(counter(11));
      expect(listener).toHaveBeenCalledExactlyOnceWith({
        variant: "set",
        key: "a",
        value: counter(11),
        ...flags,
      });
    },
  );

  it.each([
    ["the shown value of", "a local", (t: Counters) => t.delete("a"), counter(11)],
    ["the base of", "the Core's", (t: Counters) => t.mirrorDelete(["a"]), counter(1)],
  ])("should corpse %s an entry on %s delete", (_, __, remove, corpse) => {
    const { table } = newTable((b) => ({ ...b, n: b.n + 10 }));
    table.set("a", counter(1));
    remove(table);
    expect(table.getTombstone("a")?.corpse).toEqual(corpse);
  });

  it("should pass the base to a setter", () => {
    const { table, bases } = newTable((b) => ({ ...b, n: b.n + 10 }));
    table.set("a", counter(1));
    table.set("a", (prev) => (prev == null ? prev : { ...prev, n: prev.n + 1 }));
    expect(bases.get("a")).toEqual(counter(2));
    expect(table.get("a")).toEqual(counter(12));
  });

  it("should notify nothing when the shown value does not change", () => {
    const { table, bases } = newTable(() => counter(5));
    table.set("a", counter(1));
    const listener = vi.fn();
    table.subscribe(listener);
    table.set("a", counter(2));
    expect(listener).not.toHaveBeenCalled();
    expect(bases.get("a")).toEqual(counter(2));
    expect(table.get("a")).toEqual(counter(5));
  });

  it("should restore the base when a write that shows no change rolls back", () => {
    const { table, bases } = newTable(() => counter(5));
    table.set("a", counter(1));
    const rollback = table.set("a", counter(2));
    rollback();
    expect(bases.get("a")).toEqual(counter(1));
    expect(table.get("a")).toEqual(counter(5));
  });

  it("should restore the base, not the shown value, on a rollback", () => {
    let offset = 10;
    const { table } = newTable((b) => ({ ...b, n: b.n + offset }));
    table.set("a", counter(1));
    const rollback = table.set("a", counter(2));
    offset = 20;
    rollback();
    expect(table.get("a")).toEqual(counter(21));
  });

  it.each([
    ["key", (t: query.Table<string, Counter>) => t.delete("a")],
    ["filter", (t: query.Table<string, Counter>) => t.delete(({ key }) => key === "a")],
  ])(
    "should restore the base, not the shown value, when undoing a delete by %s",
    (_, remove) => {
      let offset = 10;
      const { table } = newTable((b) => ({ ...b, n: b.n + offset }));
      table.set("a", counter(1));
      const restore = remove(table);
      offset = 20;
      restore();
      expect(table.get("a")).toEqual(counter(21));
    },
  );

  it("should list the keys that the interceptor shows over a base as overlaid", () => {
    const { table, bases } = newTable((b) => ({ ...b, n: b.n + 10 }));
    table.set("a", counter(1));
    expect([...table.overlaid()]).toEqual(["a"]);
    bases.delete("a");
    expect([...table.overlaid()]).toEqual([]);
  });

  it("should list no overlaid keys without an interceptor", () => {
    const table = new query.Table<string, Counter>(TABLE_PARAMS);
    table.set("a", counter(1));
    expect([...table.overlaid()]).toEqual([]);
  });

  it("should throw when the table already has an interceptor", () => {
    const { table } = newTable((b) => b);
    expect(() => table.intercept(createOverlay((b) => b).interceptor)).toThrow(
      "The table already has an interceptor",
    );
  });
});

describe("delete rollback", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (name: string): Doc => ({ key: "k1", name });

  const newTable = (
    fetch: (keys: string[]) => Promise<Doc[]>,
    onError: (error: Error) => void = noopError,
  ) => new query.Table<string, Doc>({ name: "documents", onError, fetch });

  it("should fetch the restored entries again", async () => {
    let stored = doc("a");
    const table = newTable(async () => [stored]);
    table.set("k1", doc("a"));
    const rollback = table.delete("k1");
    stored = doc("b");
    rollback();
    expect(table.get("k1")).toEqual(doc("a"));
    await expect.poll(() => table.get("k1")).toEqual(doc("b"));
  });

  it("should not fetch the entries an evict restores", async () => {
    const fetch = vi.fn(async () => [doc("b")]);
    const table = newTable(fetch);
    table.set("k1", doc("a"));
    table.evict("k1")();
    await sleep.sleep(TimeSpan.milliseconds(30));
    expect(fetch).not.toHaveBeenCalled();
    expect(table.get("k1")).toEqual(doc("a"));
  });

  it("should report a failed fetch of the restored entries", async () => {
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const onError = vi.fn();
    const table = newTable(async () => {
      throw new Error("boom");
    }, onError);
    table.set("k1", doc("a"));
    table.delete("k1")();
    await vi.advanceTimersByTimeAsync(TimeSpan.seconds(8).milliseconds);
    expect(onError).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        message: "Failed to refresh cached data",
        cause: expect.objectContaining({ message: "boom" }),
      }),
    );
  });

  it.each([
    ["cannot reach the Core", () => new Unreachable()],
    ["runs after a logout", () => new MissingCredentialsError()],
    ["runs with an invalid token", () => new InvalidTokenError()],
    ["runs with an expired token", () => new ExpiredTokenError()],
    ["runs after its session ended", () => new SessionEndedError()],
    ["runs with rejected credentials", () => new InvalidCredentialsError()],
    ["runs as a disabled user", () => new UserDisabledError()],
  ])("should not report a fetch that %s", async (_, offline) => {
    const onError = vi.fn();
    const fetch = vi.fn(async (): Promise<Doc[]> => {
      throw offline();
    });
    const table = newTable(fetch, onError);
    table.set("k1", doc("a"));
    table.delete("k1")();
    await expect.poll(() => fetch.mock.calls.length).toBe(1);
    await sleep.sleep(TimeSpan.milliseconds(10));
    expect(onError).not.toHaveBeenCalled();
    expect(table.get("k1")).toEqual(doc("a"));
  });
});

describe("set rollback", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (name: string): Doc => ({ key: "k1", name });

  const newTable = (fetch: (keys: string[]) => Promise<Doc[]>) =>
    new query.Table<string, Doc>({ name: "documents", onError: noopError, fetch });

  it("should keep a stream set that landed after the set", () => {
    const table = newTable(async () => [doc("c")]);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.mirrorSet("k1", doc("c"));
    rollback();
    expect(table.get("k1")).toEqual(doc("c"));
  });

  it("should keep a stream set that landed after a create", () => {
    const table = newTable(async () => [doc("c")]);
    const rollback = table.set("k1", doc("b"));
    table.mirrorSet("k1", doc("c"));
    rollback();
    expect(table.get("k1")).toEqual(doc("c"));
  });

  it("should keep a fetched record and fetch its key again", async () => {
    const table = newTable(async () => [doc("d")]);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.ingest(doc("c"));
    rollback();
    await expect.poll(() => table.get("k1")).toEqual(doc("d"));
  });

  it("should undo a set that a later local set replaced", async () => {
    const fetch = vi.fn(async () => [doc("d")]);
    const table = newTable(fetch);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.set("k1", doc("c"));
    rollback();
    await sleep.sleep(TimeSpan.milliseconds(30));
    expect(fetch).not.toHaveBeenCalled();
    expect(table.get("k1")).toEqual(doc("a"));
  });

  it("should not fetch a key that no later write replaced", async () => {
    const fetch = vi.fn(async () => [doc("c")]);
    const table = newTable(fetch);
    table.ingest(doc("a"));
    table.set("k1", doc("b"))();
    await sleep.sleep(TimeSpan.milliseconds(30));
    expect(fetch).not.toHaveBeenCalled();
    expect(table.get("k1")).toEqual(doc("a"));
  });

  it("should keep a stream set equal to the set", async () => {
    const fetch = vi.fn(async () => [doc("b")]);
    const table = newTable(fetch);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.mirrorSet("k1", doc("b"));
    rollback();
    expect(table.get("k1")).toEqual(doc("b"));
    await expect.poll(() => fetch).toHaveBeenCalled();
  });

  it("should keep a stream set that a later local set replaced", () => {
    const table = newTable(async () => [doc("d")]);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.mirrorSet("k1", doc("c"));
    table.set("k1", doc("d"));
    rollback();
    expect(table.get("k1")).toEqual(doc("d"));
  });

  it("should keep a stream set between two sets that roll back", () => {
    const table = newTable(async () => [doc("c")]);
    table.ingest(doc("a"));
    const first = table.set("k1", doc("b"));
    table.mirrorSet("k1", doc("c"));
    const second = table.set("k1", doc("d"));
    second();
    first();
    expect(table.get("k1")).toEqual(doc("c"));
  });

  it("should roll back a set after a delete on the key rolls back", () => {
    const table = newTable(async () => [doc("a")]);
    table.ingest(doc("a"));
    const set = table.set("k1", doc("b"));
    const del = table.delete("k1");
    del();
    set();
    expect(table.get("k1")).toEqual(doc("a"));
  });

  it("should not fetch a key that the stream deleted", async () => {
    const fetch = vi.fn(async () => [doc("c")]);
    const table = newTable(fetch);
    table.ingest(doc("a"));
    const rollback = table.set("k1", doc("b"));
    table.mirrorDelete(["k1"]);
    rollback();
    await sleep.sleep(TimeSpan.milliseconds(30));
    expect(fetch).not.toHaveBeenCalled();
    expect(table.status("k1")).toBe("tombstoned");
  });
});

describe("seqOf", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (name: string): Doc => ({ key: "k1", name });

  it("should return zero for an entry that no read wrote", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.set("k1", doc("a"));
    expect(table.seqOf("k1")).toBe(0);
  });

  it("should return the seq of the read that wrote the entry", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    expect(table.seqOf("k1")).toBe(3);
  });

  it("should take the seq of a read that left the entry as it was", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    table.ingest([doc("a")], { seq: 5 });
    expect(table.seqOf("k1")).toBe(5);
  });

  it("should keep the seq when an if-absent read skips the entry", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    table.ingest([doc("b")], { mode: "if-absent", seq: 5 });
    expect(table.seqOf("k1")).toBe(3);
  });

  it("should keep the seq when the entry was written since the read began", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    await table.track(async (since) => {
      table.set("k1", doc("b"));
      table.ingest([doc("c")], { since, seq: 5 });
    });
    expect(table.seqOf("k1")).toBe(3);
  });

  it("should forget the seq when the stream opens", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    await table.track(async (since) => {
      table.streamOpened();
      table.ingest([doc("b")], { since, seq: 5 });
    });
    expect(table.seqOf("k1")).toBe(0);
    table.ingest([doc("c")], { seq: 6 });
    expect(table.seqOf("k1")).toBe(6);
  });

  it("should forget the seq of a deleted entry", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("a")], { seq: 3 });
    table.delete("k1");
    expect(table.seqOf("k1")).toBe(0);
  });

  it("should take the seq that a fetch answers", async () => {
    const fetch = vi.fn(async () => ({ records: [doc("a")], seq: 7 }));
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    await table.retrieve(["k1"]);
    expect(table.seqOf("k1")).toBe(7);
  });

  describe("split fetch", () => {
    const keyed = (key: string): Doc => ({ key, name: key });
    const keys = ["k1", "k2", "k3", "gone"];

    it("should take the oldest seq of the halves", async () => {
      const fetch = vi.fn(async (batch: string[]) => {
        if (batch.includes("gone")) throw new NotFoundError("gone");
        return { records: batch.map(keyed), seq: batch.includes("k1") ? 9 : 4 };
      });
      const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
      table.ingest(keys.map(keyed), { seq: 2 });
      await table.reconcile();
      expect(fetch).toHaveBeenCalledWith(["k1", "k2"]);
      expect(fetch).toHaveBeenCalledWith(["k3"]);
      expect(["k1", "k2", "k3"].map((k) => table.seqOf(k))).toEqual([4, 4, 4]);
    });

    it("should take no seq when one half reports none", async () => {
      const fetch = vi.fn(async (batch: string[]) => {
        if (batch.includes("gone")) throw new NotFoundError("gone");
        if (batch.includes("k3")) return batch.map(keyed);
        return { records: batch.map(keyed), seq: 9 };
      });
      const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
      table.ingest(keys.map(keyed), { seq: 2 });
      await table.reconcile();
      expect(fetch).toHaveBeenCalledWith(["k3"]);
      expect(["k1", "k2", "k3"].map((k) => table.seqOf(k))).toEqual([2, 2, 2]);
    });
  });
});

describe("a fetch against a write during it", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (name: string): Doc => ({ key: "k1", name });
  type Ingest = (
    table: query.Table<string, Doc>,
    value: Doc,
    opts: query.IngestOptions,
  ) => void;
  const forms: Array<[string, Ingest]> = [
    ["records", (table, value, opts) => table.ingest([value], opts)],
    ["one key", (table, value, opts) => table.ingest(value.key, value, opts)],
  ];
  type Skipped = Mock<(writes: ReadonlyMap<string, query.Stamp>) => void>;
  // Expects one report of the key, with the stamp of a write after since that a fetch
  // started now comes after.
  const expectSkipped = async (
    table: query.Table<string, Doc>,
    skipped: Skipped,
    since: query.Stamp,
  ) => {
    const now = await table.track(async (stamp) => await Promise.resolve(stamp));
    expect(skipped).toHaveBeenCalledOnce();
    const [writes] = skipped.mock.calls[0];
    expect([...writes.keys()]).toEqual(["k1"]);
    expect(writes.get("k1")).toBeGreaterThan(since);
    expect(writes.get("k1")).toBeLessThanOrEqual(now);
  };

  describe.each(forms)("ingested by %s", (_, ingest) => {
    it.each([
      { read: 6, shown: "read" },
      { read: 5, shown: "read" },
      { read: 4, shown: "frame" },
      { read: 0, shown: "frame" },
    ])(
      "should show the $shown when the fetch read seq $read and a frame at seq 5 came",
      async ({ read, shown }) => {
        const table = new query.Table<string, Doc>(TABLE_PARAMS);
        const skipped = vi.fn();
        table.hold({ held: () => [], skipped });
        table.ingest([doc("a")], { seq: 3 });
        await table.track(async (since) => {
          table.mirrorSet("k1", doc("frame"), 5);
          ingest(table, doc("read"), { since, seq: read });
        });
        expect(table.get("k1")).toEqual(doc(shown));
        expect(skipped).not.toHaveBeenCalled();
      },
    );

    it("should keep the entry of a newer read when an older read lands", async () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      table.ingest([doc("a")], { seq: 3 });
      await table.track(async (older) => {
        await table.track(async (newer) => {
          ingest(table, doc("newer"), { since: newer, seq: 7 });
        });
        ingest(table, doc("older"), { since: older, seq: 6 });
      });
      expect(table.get("k1")).toEqual(doc("newer"));
    });

    it("should skip a read when a write with no seq came before a frame, and tell each holder", async () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      const skipped: Skipped = vi.fn();
      table.hold({ held: () => [], skipped });
      table.ingest([doc("a")], { seq: 3 });
      let read: query.Stamp = 0;
      await table.track(async (since) => {
        read = since;
        table.set("k1", doc("local"));
        table.mirrorSet("k1", doc("frame"), 5);
        ingest(table, doc("read"), { since, seq: 9 });
      });
      expect(table.get("k1")).toEqual(doc("frame"));
      await expectSkipped(table, skipped, read);
    });

    it("should show a read at seq 1 after a read at seq 0", async () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      await table.track(async (since) => ingest(table, doc("zero"), { since, seq: 0 }));
      await table.track(async (since) => ingest(table, doc("one"), { since, seq: 1 }));
      expect(table.get("k1")).toEqual(doc("one"));
    });

    it("should keep a read at seq 1 when a read at seq 0 lands after it", async () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      await table.track(async (older) => {
        await table.track(async (newer) => {
          ingest(table, doc("one"), { since: newer, seq: 1 });
        });
        ingest(table, doc("zero"), { since: older, seq: 0 });
      });
      expect(table.get("k1")).toEqual(doc("one"));
    });
  });

  describe("by a set with a seq", () => {
    it("should keep the local origin", () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      table.ingest([doc("a")], { seq: 3 });
      const listener = vi.fn();
      table.subscribe(listener);
      table.set("k1", doc("echo"), 5);
      expect(listener).toHaveBeenCalledExactlyOnceWith({
        variant: "set",
        key: "k1",
        value: doc("echo"),
        origin: "local",
      });
    });

    it.each([
      { read: 6, shown: "read" },
      { read: 5, shown: "read" },
      { read: 4, shown: "echo" },
    ])(
      "should show the $shown when the fetch read seq $read and a set at seq 5 came",
      async ({ read, shown }) => {
        const table = new query.Table<string, Doc>(TABLE_PARAMS);
        const skipped = vi.fn();
        table.hold({ held: () => [], skipped });
        table.ingest([doc("a")], { seq: 3 });
        await table.track(async (since) => {
          table.set("k1", doc("echo"), 5);
          table.ingest([doc("read")], { since, seq: read });
        });
        expect(table.get("k1")).toEqual(doc(shown));
        expect(skipped).not.toHaveBeenCalled();
      },
    );
  });

  describe("in each order of writes and reads", () => {
    // A set has no seq, a number is a frame at that seq, and a reopen is the change
    // stream opening again.
    type Step = "set" | "reopen" | number;
    interface Order {
      name: string;
      before?: Step[];
      during?: Step[];
      read?: number;
      shown: "entry" | "set" | "frame" | "read";
      reported: "never" | "refresh" | "reconcile" | "always";
    }
    const apply = (table: query.Table<string, Doc>, steps: Step[] = []) =>
      steps.forEach((step) => {
        if (step === "set") table.set("k1", doc("set"));
        else if (step === "reopen") table.streamOpened();
        else table.mirrorSet("k1", doc("frame"), step);
      });
    // The entry holds a read at seq 5.
    const orders: Order[] = [
      {
        name: "no write comes, and the read is below the held seq",
        read: 4,
        shown: "entry",
        reported: "never",
      },
      {
        name: "no write comes, and the read is at the held seq",
        read: 5,
        shown: "entry",
        reported: "never",
      },
      {
        name: "no write comes, and the read is above the held seq",
        read: 6,
        shown: "read",
        reported: "never",
      },
      {
        name: "no write comes, and the read has no seq",
        shown: "read",
        reported: "never",
      },
      {
        name: "no write comes, and the read is at seq 0",
        read: 0,
        shown: "entry",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, and the read is below the held seq",
        before: ["set"],
        read: 4,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, and the read is at the held seq",
        before: ["set"],
        read: 5,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, and the read is above the held seq",
        before: ["set"],
        read: 6,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, and the read has no seq",
        before: ["set"],
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, and the read is at seq 0",
        before: ["set"],
        read: 0,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes during the fetch, and the read is below the held seq",
        during: ["set"],
        read: 4,
        shown: "set",
        reported: "always",
      },
      {
        name: "a set comes during the fetch, and the read is at the held seq",
        during: ["set"],
        read: 5,
        shown: "set",
        reported: "always",
      },
      {
        name: "a set comes during the fetch, and the read is above the held seq",
        during: ["set"],
        read: 6,
        shown: "set",
        reported: "always",
      },
      {
        name: "a set comes during the fetch, and the read has no seq",
        during: ["set"],
        shown: "set",
        reported: "always",
      },
      {
        name: "a set comes during the fetch, and the read is at seq 0",
        during: ["set"],
        read: 0,
        shown: "set",
        reported: "always",
      },
      {
        name: "a frame at seq 7 comes before the fetch, and the read is at seq 6",
        before: [7],
        read: 6,
        shown: "frame",
        reported: "never",
      },
      {
        name: "a frame at seq 7 comes before the fetch, and the read is at seq 7",
        before: [7],
        read: 7,
        shown: "read",
        reported: "never",
      },
      {
        name: "a frame at seq 7 comes before the fetch, and the read has no seq",
        before: [7],
        shown: "read",
        reported: "never",
      },
      {
        name: "a frame at seq 7 comes before the fetch, and the read is at seq 0",
        before: [7],
        read: 0,
        shown: "frame",
        reported: "never",
      },
      {
        name: "a frame at seq 7 comes during the fetch, and the read is at seq 6",
        during: [7],
        read: 6,
        shown: "frame",
        reported: "reconcile",
      },
      {
        name: "a frame at seq 7 comes during the fetch, and the read is at seq 7",
        during: [7],
        read: 7,
        shown: "read",
        reported: "never",
      },
      {
        name: "a frame at seq 7 comes during the fetch, and the read has no seq",
        during: [7],
        shown: "frame",
        reported: "reconcile",
      },
      {
        name: "a frame at seq 7 comes during the fetch, and the read is at seq 0",
        during: [7],
        read: 0,
        shown: "frame",
        reported: "reconcile",
      },
      {
        name: "a set, then a frame at seq 7, come before the fetch, and the read is at seq 6",
        before: ["set", 7],
        read: 6,
        shown: "frame",
        reported: "never",
      },
      {
        name: "a set, then a frame at seq 7, come before the fetch, and the read is at seq 7",
        before: ["set", 7],
        read: 7,
        shown: "read",
        reported: "never",
      },
      {
        name: "a frame at seq 7, then a set, come before the fetch, and the read is at seq 7",
        before: [7, "set"],
        read: 7,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set comes before the fetch, a frame at seq 7 during it, and the read is at seq 6",
        before: ["set"],
        during: [7],
        read: 6,
        shown: "frame",
        reported: "always",
      },
      {
        name: "a set comes before the fetch, a frame at seq 7 during it, and the read is at seq 7",
        before: ["set"],
        during: [7],
        read: 7,
        shown: "read",
        reported: "never",
      },
      {
        name: "a set, then a frame at seq 7, come during the fetch, and the read is at seq 9",
        during: ["set", 7],
        read: 9,
        shown: "frame",
        reported: "always",
      },
      {
        name: "the stream reopens before the fetch, and the read is below the held seq",
        before: ["reopen"],
        read: 4,
        shown: "read",
        reported: "never",
      },
      {
        name: "the stream reopens before the fetch, and the read is at seq 0",
        before: ["reopen"],
        read: 0,
        shown: "read",
        reported: "never",
      },
      {
        name: "the stream reopens and a frame at seq 2 comes before the fetch, and the read is at seq 1",
        before: ["reopen", 2],
        read: 1,
        shown: "frame",
        reported: "never",
      },
      {
        name: "the stream reopens and a frame at seq 2 comes before the fetch, and the read is at seq 2",
        before: ["reopen", 2],
        read: 2,
        shown: "read",
        reported: "never",
      },
      {
        name: "the stream reopens and a set comes before the fetch, a frame at seq 2 during it, and the read is at seq 1",
        before: ["reopen", "set"],
        during: [2],
        read: 1,
        shown: "frame",
        reported: "always",
      },
      {
        name: "the stream reopens during the fetch, and the read is at seq 9",
        during: ["reopen"],
        read: 9,
        shown: "read",
        reported: "never",
      },
      {
        name: "the stream reopens and a frame at seq 2 comes during the fetch, and the read is at seq 9",
        during: ["reopen", 2],
        read: 9,
        shown: "frame",
        reported: "reconcile",
      },
    ];

    describe.each(["refresh", "reconcile"] as const)("by a %s", (kind) => {
      it.each(orders)(
        "should show the $shown when $name",
        async ({ before, during, read, shown, reported }) => {
          const answers: Array<(answer: query.Answer<Doc>) => void> = [];
          const table = new query.Table<string, Doc>({
            ...TABLE_PARAMS,
            fetch: async () =>
              await new Promise<query.Answer<Doc>>((resolve) => answers.push(resolve)),
          });
          const skipped = vi.fn();
          table.hold({ held: () => [], skipped });
          table.ingest([doc("entry")], { seq: 5 });
          apply(table, before);
          const fetched =
            kind === "refresh"
              ? table.retrieve(["k1"], { refresh: true })
              : table.reconcile();
          await expect.poll(() => answers.length).toBe(1);
          apply(table, during);
          const records = [doc("read")];
          answers[0](read == null ? { records } : { records, seq: read });
          await fetched;
          expect(table.get("k1")).toEqual(doc(shown));
          const told = reported === "always" || reported === kind;
          expect(skipped).toHaveBeenCalledTimes(told ? 1 : 0);
        },
      );
    });
  });

  describe("by a reconcile", () => {
    const newHeld = () => {
      const answers: Array<(answer: query.Answer<Doc>) => void> = [];
      const table = new query.Table<string, Doc>({
        ...TABLE_PARAMS,
        fetch: async () =>
          await new Promise<query.Answer<Doc>>((resolve) => answers.push(resolve)),
      });
      const skipped: Skipped = vi.fn();
      table.hold({ held: () => [], skipped });
      table.ingest([doc("a")], { seq: 3 });
      return { table, answers, skipped };
    };

    it("should tell each holder of a key that a frame during it kept out", async () => {
      const { table, answers, skipped } = newHeld();
      const before = await table.track(async (since) => await Promise.resolve(since));
      const reconciled = table.reconcile();
      table.mirrorSet("k1", doc("frame"), 5);
      answers[0]({ records: [doc("read")], seq: 4 });
      await reconciled;
      expect(table.get("k1")).toEqual(doc("frame"));
      await expectSkipped(table, skipped, before);
    });

    it.each([
      {
        kind: "refresh",
        start: async (table: query.Table<string, Doc>) =>
          await table.retrieve(["k1"], { refresh: true }),
      },
      {
        kind: "refetch",
        start: async (table: query.Table<string, Doc>) => table.refetch(["k1"]),
      },
    ])(
      "should tell each holder of a key that a frame kept out of a fetch again after a $kind spanned it",
      async ({ start }) => {
        const { table, answers, skipped } = newHeld();
        const started = start(table);
        await expect.poll(() => answers.length).toBe(1);
        const reconciled = table.reconcile();
        await expect.poll(() => answers.length).toBe(2);
        answers[1]({ records: [doc("a")], seq: 3 });
        await reconciled;
        answers[0]({ records: [doc("a")], seq: 3 });
        await started;
        await expect.poll(() => answers.length).toBe(3);
        const before = await table.track(async (since) => await Promise.resolve(since));
        table.mirrorSet("k1", doc("frame"), 5);
        answers[2]({ records: [doc("read")], seq: 4 });
        await expect.poll(() => skipped.mock.calls.length).toBe(1);
        expect(table.get("k1")).toEqual(doc("frame"));
        await expectSkipped(table, skipped, before);
      },
    );

    it("should not tell a holder of a key whose entry holds the read", async () => {
      const { table, answers, skipped } = newHeld();
      const reconciled = table.reconcile();
      answers[0]({ records: [doc("a")], seq: 3 });
      await reconciled;
      expect(skipped).not.toHaveBeenCalled();
    });

    it("should not tell a holder of a key that a newer read during it kept out", async () => {
      const { table, answers, skipped } = newHeld();
      const reconciled = table.reconcile();
      await table.track(async (since) => {
        table.ingest([doc("newer")], { since, mode: "set", seq: 6 });
      });
      answers[0]({ records: [doc("read")], seq: 5 });
      await reconciled;
      expect(table.get("k1")).toEqual(doc("newer"));
      expect(skipped).not.toHaveBeenCalled();
    });
  });
  describe("to a key the table did not hold", () => {
    const newHeld = () => {
      const answers: Array<(answer: query.Answer<Doc>) => void> = [];
      const fetch = vi.fn(
        async (_: string[]) =>
          await new Promise<query.Answer<Doc>>((resolve) => answers.push(resolve)),
      );
      const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
      return { table, answers, fetch };
    };
    // A frame that the table cannot apply without the record, such as a partial update.
    const frame = (table: query.Table<string, Doc>, seq?: number) =>
      table.mirrorSet("k1", (prev) => (prev == null ? undefined : doc("frame")), seq);

    it.each([{ seq: 5 }, { seq: undefined }])(
      "should fetch the key again when the read predates a frame at seq $seq",
      async ({ seq }) => {
        const { table, answers } = newHeld();
        const read = table.retrieve(["k1"]);
        await expect.poll(() => answers.length).toBe(1);
        frame(table, seq);
        answers[0]({ records: [doc("read")], seq: 4 });
        expect(await read).toEqual([doc("read")]);
        await expect.poll(() => answers.length).toBe(2);
        answers[1]({ records: [doc("frame")], seq: 5 });
        await expect.poll(() => table.get("k1")).toEqual(doc("frame"));
      },
    );

    it("should not fetch the key again when the read holds the frame", async () => {
      const { table, answers, fetch } = newHeld();
      const read = table.retrieve(["k1"]);
      await expect.poll(() => answers.length).toBe(1);
      frame(table, 5);
      answers[0]({ records: [doc("read")], seq: 5 });
      await read;
      // A fetch again of "k1" would join this batch.
      const next = table.retrieve(["k2"]);
      await expect.poll(() => answers.length).toBe(2);
      answers[1]({ records: [], seq: 6 });
      await next;
      expect(fetch.mock.calls.map(([keys]) => keys)).toEqual([["k1"], ["k2"]]);
    });

    it("should fetch the key again when a frame lands before the answer of the refetch", async () => {
      const { table, answers } = newHeld();
      const read = table.retrieve(["k1"]);
      await expect.poll(() => answers.length).toBe(1);
      frame(table, 5);
      answers[0]({ records: [doc("read")], seq: 4 });
      await read;
      await expect.poll(() => answers.length).toBe(2);
      table.mirrorSet("k1", (prev) => prev && doc(`${prev.name}+6`), 6);
      answers[1]({ records: [doc("five")], seq: 5 });
      await expect.poll(() => answers.length).toBe(3);
      expect(table.get("k1")).toEqual(doc("read+6"));
      answers[2]({ records: [doc("six")], seq: 6 });
      await expect.poll(() => table.get("k1")).toEqual(doc("six"));
    });

    it("should keep the entry from a read that predates a frame and a reopen until a later read", async () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      await table.track(async (since) => {
        frame(table, 5);
        table.ingest([doc("read")], { since, seq: 4 });
        table.streamOpened();
        table.ingest([doc("stale")], { since, seq: 5 });
      });
      expect(table.get("k1")).toEqual(doc("read"));
      await table.track(async (since) => {
        table.ingest([doc("later")], { since, seq: 1 });
      });
      expect(table.get("k1")).toEqual(doc("later"));
    });

    it("should not store the record of a read that predates its delete", async () => {
      const { table, answers } = newHeld();
      const read = table.retrieve(["k1"]);
      await expect.poll(() => answers.length).toBe(1);
      table.mirrorDelete(["k1"]);
      answers[0]({ records: [doc("read")], seq: 4 });
      expect(await read).toEqual([]);
      expect(table.status("k1")).toBe("unknown");
    });

    it("should not fetch the key again for a frame before the read", async () => {
      const { table, answers, fetch } = newHeld();
      frame(table, 5);
      const read = table.retrieve(["k1"]);
      await expect.poll(() => answers.length).toBe(1);
      answers[0]({ records: [doc("read")], seq: 5 });
      await read;
      const next = table.retrieve(["k2"]);
      await expect.poll(() => answers.length).toBe(2);
      answers[1]({ records: [], seq: 6 });
      await next;
      expect(fetch.mock.calls.map(([keys]) => keys)).toEqual([["k1"], ["k2"]]);
    });
  });
});

describe("a set of values since a stamp", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (key: string, name: string): Doc => ({ key, name });

  it("should skip a key that a frame wrote after the stamp", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("k1", "a"), doc("k2", "a")], { seq: 3 });
    await table.track(async (since) => {
      table.mirrorSet("k1", doc("k1", "frame"), 5);
      table.set([doc("k1", "set"), doc("k2", "set")], { since });
    });
    expect(table.get("k1")).toEqual(doc("k1", "frame"));
    expect(table.get("k2")).toEqual(doc("k2", "set"));
  });

  it("should skip a key that this client set after the stamp", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("k1", "a")]);
    await table.track(async (since) => {
      table.set("k1", doc("k1", "local"));
      table.set([doc("k1", "set")], { since });
    });
    expect(table.get("k1")).toEqual(doc("k1", "local"));
  });

  it("should skip every key when the table was reset after the stamp", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("k1", "a")]);
    await table.track(async (since) => {
      table.reset();
      table.ingest([doc("k1", "b")]);
      table.set([doc("k1", "set")], { since });
    });
    expect(table.get("k1")).toEqual(doc("k1", "b"));
  });

  it("should write a key with the local origin, and keep it from an older fetch", async () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.ingest([doc("k1", "a")]);
    const listener = vi.fn();
    table.subscribe(listener);
    await table.track(async (older) => {
      await table.track(async (since) => {
        table.set([doc("k1", "set")], { since });
      });
      table.ingest([doc("k1", "old")], { since: older, mode: "set" });
    });
    expect(table.get("k1")).toEqual(doc("k1", "set"));
    expect(setEvents(listener)).toEqual([
      [expect.objectContaining({ key: "k1", origin: "local" })],
    ]);
  });
});

describe("refetch", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (name: string): Doc => ({ key: "k1", name });

  it("should not report an entry the Core no longer holds", async () => {
    const onError = vi.fn();
    const fetch = vi.fn(async (): Promise<Doc[]> => []);
    const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
    table.set("k1", doc("a"));
    table.refetch(["k1"]);
    await expect.poll(() => fetch.mock.calls.length).toBe(1);
    await sleep.sleep(TimeSpan.milliseconds(10));
    expect(onError).not.toHaveBeenCalled();
  });

  it("should return from a fetch listener before its fetch lands", async () => {
    let land: (docs: Doc[]) => void = () => {};
    const fetch = vi.fn(
      async () =>
        await new Promise<Doc[]>((resolve) => {
          land = resolve;
        }),
    );
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    table.set("k1", doc("a"));
    const listener = query
      .createFetchListener<z.ZodString, string, Doc>("changes", z.string())
      .bind(table);
    expect(listener.onChange(["k1"])).toBeUndefined();
    await expect.poll(() => fetch.mock.calls.length).toBe(1);
    expect(table.get("k1")).toEqual(doc("a"));
    land([doc("b")]);
    await expect.poll(() => table.get("k1")).toEqual(doc("b"));
  });

  it("should fetch a key again when the first fetch of it predates its change", async () => {
    const answers: Array<(docs: Doc[]) => void> = [];
    const fetch = vi.fn(
      async (_: string[]) =>
        await new Promise<Doc[]>((resolve) => answers.push(resolve)),
    );
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    const listener = query
      .createFetchListener<z.ZodString, string, Doc>("changes", z.string())
      .bind(table);
    const retrieved = table.retrieve(["k1"]);
    await expect.poll(() => answers.length).toBe(1);
    listener.onChange(["k1", "k2"]);
    answers[0]([doc("a")]);
    await retrieved;
    await expect.poll(() => answers.length).toBe(2);
    answers[1]([doc("b")]);
    await expect.poll(() => table.get("k1")).toEqual(doc("b"));
    expect(fetch.mock.calls).toEqual([[["k1"]], [["k1"]]]);
  });

  it("should fetch the keys again when a reconcile runs during the fetch", async () => {
    let name = "a";
    const { promise: released, resolve: release } = Promise.withResolvers<void>();
    const fetch = vi.fn(async (keys: string[]) => {
      const fetched = keys.map((key) => ({ key, name }));
      if (fetch.mock.calls.length === 1) await released;
      return fetched;
    });
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    table.set("k1", doc("a"));
    table.refetch(["k1", "k2"]);
    await expect.poll(() => fetch.mock.calls.length).toBe(1);
    name = "b";
    await table.reconcile();
    release();
    await expect.poll(() => fetch.mock.calls.length).toBe(3);
    await expect
      .poll(() => table.get(["k1", "k2"]))
      .toEqual([
        { key: "k1", name: "b" },
        { key: "k2", name: "b" },
      ]);
  });

  it("should count a record that only the fetch after a reconcile finds as a change", async () => {
    const answers: Array<(docs: Doc[]) => void> = [];
    const fetch = vi.fn(
      async () => await new Promise<Doc[]>((resolve) => answers.push(resolve)),
    );
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    const listener = vi.fn();
    table.subscribe(listener);
    const retrieved = table.retrieve(["k1"]);
    await expect.poll(() => answers.length).toBe(1);
    await table.reconcile();
    answers[0]([]);
    await retrieved;
    await expect.poll(() => answers.length).toBe(2);
    answers[1]([doc("a")]);
    await expect.poll(() => listener.mock.calls.length).toBe(1);
    expect(listener).toHaveBeenCalledExactlyOnceWith({
      variant: "set",
      key: "k1",
      value: doc("a"),
      origin: "fetch",
      added: true,
    });
  });

  it("should not tell a holder of a key that a frame during it kept out", async () => {
    const answers: Array<(answer: query.Answer<Doc>) => void> = [];
    const table = new query.Table<string, Doc>({
      ...TABLE_PARAMS,
      fetch: async () =>
        await new Promise<query.Answer<Doc>>((resolve) => answers.push(resolve)),
    });
    const skipped = vi.fn();
    table.hold({ held: () => [], skipped });
    table.ingest([doc("a")], { seq: 3 });
    table.refetch(["k1", "k2"]);
    await expect.poll(() => answers.length).toBe(1);
    table.mirrorSet("k1", doc("frame"), 5);
    answers[0]({ records: [doc("read"), { key: "k2", name: "b" }], seq: 4 });
    await expect.poll(() => table.get("k2")).toEqual({ key: "k2", name: "b" });
    expect(table.get("k1")).toEqual(doc("frame"));
    expect(skipped).not.toHaveBeenCalled();
  });

  describe("failure", () => {
    const useFakeTimers = (): void => {
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
    };
    const failing = (failures: number, name = "b") => {
      let calls = 0;
      return vi.fn(async (): Promise<Doc[]> => {
        if (++calls <= failures) throw new Error("internal");
        return [doc(name)];
      });
    };
    // The waits of the three retries, and the fetch debounce before each fetch.
    const retryWaits = TimeSpan.seconds(1 + 2 + 4 + 1).milliseconds;

    it("should fetch the keys again after a failure until a fetch succeeds", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const fetch = failing(2);
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(table.get("k1")).toEqual(doc("b"));
      expect(onError).not.toHaveBeenCalled();
    });

    it("should report the failure once the retries run out", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const fetch = failing(Infinity);
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledTimes(4);
      expect(onError).toHaveBeenCalledOnce();
      expect(table.get("k1")).toEqual(doc("a"));
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledTimes(4);
    });

    it("should not retry a fetch that the Core could not answer", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const fetch = vi.fn(async (): Promise<Doc[]> => {
        throw new Unreachable();
      });
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledOnce();
      expect(onError).not.toHaveBeenCalled();
    });

    it("should not retry after the table closes", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const fetch = failing(Infinity);
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(100).milliseconds);
      expect(fetch).toHaveBeenCalledOnce();
      table.close();
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledOnce();
      expect(onError).not.toHaveBeenCalled();
    });

    it("should not retry after the table resets", async () => {
      useFakeTimers();
      const fetch = failing(Infinity);
      const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(100).milliseconds);
      table.reset();
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledOnce();
      expect(table.has("k1")).toBe(false);
    });

    it("should not retry when the table resets during the first fetch", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const failed = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async (): Promise<Doc[]> => [doc("b")]);
      fetch.mockImplementationOnce(async () => await failed.promise);
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(100).milliseconds);
      expect(fetch).toHaveBeenCalledOnce();
      table.reset();
      failed.reject(new Error("internal"));
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledOnce();
      expect(table.has("k1")).toBe(false);
      expect(onError).not.toHaveBeenCalled();
    });

    it("should keep a stream write that lands during a retry", async () => {
      useFakeTimers();
      let land: (docs: Doc[]) => void = () => {};
      const fetch = failing(1);
      const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(TimeSpan.milliseconds(100).milliseconds);
      fetch.mockImplementationOnce(
        async () =>
          await new Promise<Doc[]>((resolve) => {
            land = resolve;
          }),
      );
      await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1).milliseconds);
      expect(fetch).toHaveBeenCalledTimes(2);
      table.mirrorSet("k1", doc("frame"));
      land([doc("old")]);
      await vi.advanceTimersByTimeAsync(0);
      expect(table.get("k1")).toEqual(doc("frame"));
    });

    it("should tombstone a key that the Core no longer holds on a retry", async () => {
      useFakeTimers();
      const onError = vi.fn();
      const fetch = vi.fn(async (): Promise<Doc[]> => {
        if (fetch.mock.calls.length === 1) throw new Error("internal");
        throw new NotFoundError("gone");
      });
      const table = new query.Table<string, Doc>({ name: "documents", onError, fetch });
      table.set("k1", doc("a"));
      table.refetch(["k1"]);
      await vi.advanceTimersByTimeAsync(retryWaits);
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(table.status("k1")).toBe("tombstoned");
      expect(onError).not.toHaveBeenCalled();
    });
  });
});

describe("Tombstones", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const newTable = () => new query.Table<string, Doc>(TABLE_PARAMS);

  it("should report unknown for a never-seen key", () => {
    const table = newTable();
    expect(table.status("missing")).toBe("unknown");
    expect(table.getTombstone("missing")).toBeUndefined();
  });

  it("should report present for a live entry", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    expect(table.status("k1")).toBe("present");
    expect(table.getTombstone("k1")).toBeUndefined();
  });

  it("should corpse a deleted entry", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    const before = TimeStamp.now();
    table.delete("k1");
    const after = TimeStamp.now();
    expect(table.get("k1")).toBeUndefined();
    expect(table.status("k1")).toBe("tombstoned");
    const tombstone = table.getTombstone("k1");
    expect(tombstone?.corpse).toEqual({ key: "k1", name: "a" });
    expect(tombstone?.deletedAt.afterEq(before)).toBe(true);
    expect(tombstone?.deletedAt.beforeEq(after)).toBe(true);
  });

  it("should not corpse a delete of an absent key", () => {
    const table = newTable();
    table.delete("k1");
    expect(table.status("k1")).toBe("unknown");
    expect(table.getTombstone("k1")).toBeUndefined();
  });

  it("should corpse nothing when an entry is evicted", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.evict("k1");
    expect(table.get("k1")).toBeUndefined();
    expect(table.status("k1")).toBe("unknown");
    expect(table.getTombstone("k1")).toBeUndefined();
  });

  it("should restore an evicted entry through the returned rollback", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.evict("k1")();
    expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should notify a delete event for an evicted entry", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.evict("k1");
    expect(subscriber).toHaveBeenCalledWith({ variant: "delete", key: "k1" });
  });

  it("should clear the tombstone on a subsequent set", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    table.set("k1", { key: "k1", name: "b" });
    expect(table.status("k1")).toBe("present");
    expect(table.getTombstone("k1")).toBeUndefined();
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should keep the tombstone on an ingest", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    table.ingest({ key: "k1", name: "c" });
    expect(table.status("k1")).toBe("tombstoned");
    expect(table.get("k1")).toBeUndefined();
  });

  it("should keep the tombstone on an if-absent ingest", () => {
    const table = new query.Table<string, Doc>({
      ...TABLE_PARAMS,
      hydrate: "if-absent",
    });
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    table.ingest({ key: "k1", name: "c" });
    expect(table.status("k1")).toBe("tombstoned");
    expect(table.get("k1")).toBeUndefined();
  });

  it("should keep the tombstone on an ingest with an explicit set mode", () => {
    const table = new query.Table<string, Doc>({
      ...TABLE_PARAMS,
      hydrate: "if-absent",
    });
    table.set([
      { key: "k1", name: "a" },
      { key: "k2", name: "b" },
    ]);
    table.delete("k1");
    table.ingest(
      [
        { key: "k1", name: "c" },
        { key: "k2", name: "d" },
      ],
      { mode: "set" },
    );
    expect(table.status("k1")).toBe("tombstoned");
    expect(table.get("k2")).toEqual({ key: "k2", name: "d" });
  });

  it("should keep the tombstone on a stamped ingest", async () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    await table.track(async (since) => {
      table.ingest({ key: "k1", name: "b" }, { since });
    });
    expect(table.status("k1")).toBe("tombstoned");
  });

  describe("revivable", () => {
    const fetched = { key: "k1", name: "b" };

    const newRevivable = () => {
      const table = new query.Table<string, Doc>({
        ...TABLE_PARAMS,
        revivable: true,
      });
      table.set("k1", { key: "k1", name: "a" });
      return table;
    };

    it("should restore a key deleted before the stamp", async () => {
      const table = newRevivable();
      table.mirrorDelete(["k1"]);
      await table.track(async (since) => {
        table.ingest(fetched, { since });
      });
      expect(table.status("k1")).toBe("present");
      expect(table.get("k1")).toEqual(fetched);
    });

    it("should keep a key deleted after the stamp", async () => {
      const table = newRevivable();
      await table.track(async (since) => {
        table.delete("k1");
        table.ingest(fetched, { since });
      });
      expect(table.status("k1")).toBe("tombstoned");
    });

    it("should keep a key whose delete repeats after the stamp", async () => {
      const table = newRevivable();
      table.delete("k1");
      await table.track(async (since) => {
        table.delete("k1");
        table.ingest(fetched, { since });
      });
      expect(table.status("k1")).toBe("tombstoned");
    });

    it("should keep a key deleted after the stamp when a later set rolls back", async () => {
      const table = newRevivable();
      await table.track(async (since) => {
        table.delete("k1");
        const rollback = table.set("k1", { key: "k1", name: "c" });
        rollback();
        table.ingest(fetched, { since });
      });
      expect(table.status("k1")).toBe("tombstoned");
    });

    it("should keep the tombstone on an ingest without a stamp", () => {
      const table = newRevivable();
      table.delete("k1");
      table.ingest(fetched);
      expect(table.status("k1")).toBe("tombstoned");
    });
  });

  describe("ingestDeletes", () => {
    it("should tombstone an entry that a fetch found gone", async () => {
      const table = newTable();
      table.set("k1", { key: "k1", name: "a" });
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
      expect(table.status("k1")).toBe("tombstoned");
    });

    it("should keep an entry written after the stamp", async () => {
      const table = newTable();
      await table.track(async (since) => {
        table.set("k1", { key: "k1", name: "a" });
        table.ingestDeletes(["k1"], since);
      });
      expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
    });

    it("should skip a key that the table does not hold", async () => {
      const table = newTable();
      const subscriber = vi.fn();
      table.subscribe(subscriber);
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
      expect(subscriber).not.toHaveBeenCalled();
    });
  });

  it("should keep a key deleted during its retrieve deleted", async () => {
    let release: (docs: Doc[]) => void = () => {};
    const fetch = vi.fn(
      async () => await new Promise<Doc[]>((resolve) => (release = resolve)),
    );
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    const read = table.retrieve(["k1"]);
    await expect.poll(() => fetch).toHaveBeenCalled();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    release([{ key: "k1", name: "a" }]);
    expect(await read).toEqual([]);
    expect(table.status("k1")).toBe("tombstoned");
  });

  it("should keep a key deleted during its refresh deleted", async () => {
    let release: (docs: Doc[]) => void = () => {};
    const fetch = vi.fn(
      async () => await new Promise<Doc[]>((resolve) => (release = resolve)),
    );
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    table.set("k1", { key: "k1", name: "a" });
    const read = table.retrieve(["k1"], { refresh: true });
    await expect.poll(() => fetch).toHaveBeenCalled();
    table.delete("k1");
    release([{ key: "k1", name: "a" }]);
    expect(await read).toEqual([]);
    expect(table.status("k1")).toBe("tombstoned");
  });

  it("should corpse entries deleted through a filter", () => {
    const table = newTable();
    table.set([
      { key: "k1", name: "a" },
      { key: "k2", name: "b" },
    ]);
    table.delete((value) => value.name === "a");
    expect(table.status("k1")).toBe("tombstoned");
    expect(table.status("k2")).toBe("present");
  });

  it("should remove the tombstone when a delete is rolled back", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    const rollback = table.delete("k1");
    rollback();
    expect(table.status("k1")).toBe("present");
    expect(table.getTombstone("k1")).toBeUndefined();
    expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should restore the tombstone when a resurrecting set is rolled back", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    const rollback = table.set("k1", { key: "k1", name: "b" });
    rollback();
    expect(table.status("k1")).toBe("tombstoned");
    expect(table.getTombstone("k1")?.corpse).toEqual({ key: "k1", name: "a" });
  });
});

describe("mirror", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const newTable = () =>
    new query.Table<string, Doc>({
      ...TABLE_PARAMS,
      fetch: async (keys) => keys.map((key) => ({ key, name: "a" })),
    });
  const newDeleted = () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    return table;
  };

  it("should give a streamed set the stream origin", () => {
    const table = newTable();
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(subscriber).toHaveBeenCalledExactlyOnceWith({
      variant: "set",
      key: "k1",
      value: { key: "k1", name: "a" },
      origin: "stream",
      added: true,
    });
  });

  it("should give a streamed set the stream origin after a discovery", async () => {
    const table = newTable();
    await table.retrieve(["k1"]);
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(subscriber).toHaveBeenCalledExactlyOnceWith({
      variant: "set",
      key: "k1",
      value: { key: "k1", name: "a" },
      origin: "stream",
    });
  });

  it("should give a streamed set the stream origin after a refresh", async () => {
    const table = newTable();
    await table.retrieve(["k1"], { refresh: true });
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.mirrorSet("k1", { key: "k1", name: "a" });
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(subscriber).toHaveBeenCalledExactlyOnceWith({
      variant: "set",
      key: "k1",
      value: { key: "k1", name: "a" },
      origin: "stream",
    });
  });

  it("should skip a streamed set for a locally deleted key", () => {
    const table = newDeleted();
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(table.status("k1")).toBe("tombstoned");
    expect(subscriber).not.toHaveBeenCalled();
  });

  it("should skip a streamed set for a locally deleted key in a table without a fetch", () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(table.status("k1")).toBe("tombstoned");
    table.mirrorDelete(["k1"]);
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should skip a fetched value for a revivable key whose local delete is pending", async () => {
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, revivable: true });
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    await table.track(async (since) => {
      table.ingest("k1", { key: "k1", name: "a" }, { since });
    });
    expect(table.status("k1")).toBe("tombstoned");
  });

  it("should apply a streamed set after the streamed delete", () => {
    const table = newDeleted();
    table.mirrorSet("k1", { key: "k1", name: "a" });
    table.mirrorDelete(["k1"]);
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should tombstone a held key on a streamed delete", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.mirrorDelete(["k1"]);
    expect(table.getTombstone("k1")?.corpse).toEqual({ key: "k1", name: "a" });
  });

  it("should apply a streamed set to a key the stream deleted", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.mirrorDelete(["k1"]);
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should apply a streamed set to a key deleted while absent", () => {
    const table = newTable();
    table.delete("k1");
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should not let an older fetch restore a key the stream deleted while absent", async () => {
    const table = newTable();
    await table.track(async (since) => {
      table.mirrorDelete(["k1"]);
      table.ingest([{ key: "k1", name: "a" }], { since });
    });
    expect(table.status("k1")).toBe("unknown");
  });

  it("should not let an older fetch restore a key deleted locally while absent", async () => {
    const table = newTable();
    await table.track(async (since) => {
      table.delete("k1");
      table.ingest("k1", { key: "k1", name: "a" }, { since });
    });
    expect(table.status("k1")).toBe("unknown");
  });

  it("should let a fetch ingest a key whose delete while absent rolled back", async () => {
    const table = newTable();
    await table.track(async (since) => {
      const rollback = table.delete("k1");
      rollback();
      table.ingest([{ key: "k1", name: "a" }], { since });
    });
    expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should fetch again a key whose delete while absent rolled back", async () => {
    const table = newTable();
    await table.track(async (since) => {
      const rollback = table.delete("k1");
      table.ingest([{ key: "k1", name: "a" }], { since });
      rollback();
    });
    await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should ingest a key deleted while absent in a fetch that starts after", async () => {
    const table = newTable();
    let ingested = false;
    await table.track(async () => {
      table.mirrorDelete(["k1"]);
      await table.track(async (since) => {
        table.ingest([{ key: "k1", name: "a" }], { since });
        ingested = true;
      });
    });
    expect(ingested).toBe(true);
    expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
  });

  it("should skip a streamed set for a locally re-created key", () => {
    const table = newDeleted();
    table.set("k1", { key: "k1", name: "b" });
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should skip a streamed set after a failed re-create rolls back", () => {
    const table = newDeleted();
    table.set("k1", { key: "k1", name: "b" })();
    table.mirrorSet("k1", { key: "k1", name: "a" });
    expect(table.status("k1")).toBe("tombstoned");
  });

  it("should apply a streamed set after the delete is rolled back", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1")();
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should apply a streamed set after the pending deletes clear", () => {
    const table = newDeleted();
    table.streamOpened();
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should apply a streamed set after a reset", () => {
    const table = newDeleted();
    table.reset();
    table.mirrorSet("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  describe("keys the Core no longer holds", () => {
    const newHeld = () => {
      const table = new query.Table<string, Doc>({
        ...TABLE_PARAMS,
        fetch: async () => [],
      });
      table.set("k1", { key: "k1", name: "a" });
      return table;
    };

    it("should tombstone a vanished key and refresh the others on a refetch", async () => {
      const table = new query.Table<string, Doc>({
        ...TABLE_PARAMS,
        fetch: async (keys) => {
          if (keys.includes("k2")) throw new NotFoundError("gone");
          return keys.map((key) => ({ key, name: "fresh" }));
        },
      });
      table.set("k1", { key: "k1", name: "stale" });
      table.set("k2", { key: "k2", name: "stale" });
      table.refetch(["k1", "k2"]);
      await expect.poll(() => table.status("k2")).toBe("tombstoned");
      expect(table.get("k1")).toEqual({ key: "k1", name: "fresh" });
    });

    it("should apply a streamed set to a key a refresh found missing", async () => {
      const table = newHeld();
      await table.retrieve(["k1"], { refresh: true });
      expect(table.status("k1")).toBe("tombstoned");
      table.mirrorSet("k1", { key: "k1", name: "b" });
      expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
    });

    it("should keep a key whose create is in flight", async () => {
      const table = newHeld();
      table.hold({ held: () => [], creating: () => ["k1"] });
      await table.reconcile();
      await table.retrieve(["k1"], { refresh: true });
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
      expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
    });

    it("should apply a streamed set to a key a reconcile found missing", async () => {
      const table = newHeld();
      await table.reconcile();
      expect(table.status("k1")).toBe("tombstoned");
      table.mirrorSet("k1", { key: "k1", name: "b" });
      expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
    });

    it("should apply a streamed set to a key deleted during a reconcile", async () => {
      let release: (docs: Doc[]) => void = () => {};
      const table = new query.Table<string, Doc>({
        ...TABLE_PARAMS,
        fetch: async () => await new Promise<Doc[]>((resolve) => (release = resolve)),
      });
      table.set("k1", { key: "k1", name: "a" });
      const reconciling = table.reconcile();
      table.delete("k1");
      release([]);
      await reconciling;
      table.mirrorSet("k1", { key: "k1", name: "b" });
      expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
    });

    it("should apply a streamed set to a deleted key in a table with no fetch once the stream reopens", () => {
      const table = new query.Table<string, Doc>(TABLE_PARAMS);
      table.set("k1", { key: "k1", name: "a" });
      table.delete("k1");
      table.streamOpened();
      table.mirrorSet("k1", { key: "k1", name: "b" });
      expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
    });
  });

  describe("keys the caller cannot retrieve", () => {
    /** @returns a table whose fetch refuses a batch that holds a key in denied. */
    const newDenying = (denied: Set<string>, onError = noopError) => {
      const table = new query.Table<string, Doc>({
        name: "documents",
        onError,
        fetch: async (keys) => {
          if (keys.some((key) => denied.has(key)))
            throw new AccessDeniedError("denied");
          return keys.map((key) => ({ key, name: "fresh" }));
        },
      });
      ["k1", "k2", "k3"].forEach((key) => table.set(key, { key, name: "stale" }));
      return table;
    };

    it("should refresh the other keys and evict a denied key on a reconcile", async () => {
      const table = newDenying(new Set(["k2"]));
      await table.reconcile();
      expect(table.get(["k1", "k3"])).toEqual([
        { key: "k1", name: "fresh" },
        { key: "k3", name: "fresh" },
      ]);
      expect(table.status("k2")).toBe("unknown");
    });

    it("should refresh the other keys and evict a denied key on a refetch", async () => {
      const onError = vi.fn();
      const table = newDenying(new Set(["k2"]), onError);
      table.refetch(["k1", "k2", "k3"]);
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "fresh" });
      expect(table.get("k3")).toEqual({ key: "k3", name: "fresh" });
      expect(table.status("k2")).toBe("unknown");
      expect(onError).not.toHaveBeenCalled();
    });

    it("should hold a denied key again once the caller can retrieve it", async () => {
      const denied = new Set(["k2"]);
      const table = newDenying(denied);
      await table.reconcile();
      denied.clear();
      expect(await table.retrieve(["k2"])).toEqual([{ key: "k2", name: "fresh" }]);
    });
  });
});

describe("reset", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const newTable = () => new query.Table<string, Doc>(TABLE_PARAMS);

  it("should drop every entry and tombstone without notifying", () => {
    const table = newTable();
    const subscriber = vi.fn();
    table.subscribe(subscriber);
    table.set("k1", { key: "k1", name: "a" });
    table.set("k2", { key: "k2", name: "b" });
    table.delete("k2");
    subscriber.mockClear();
    table.reset();
    expect(subscriber).not.toHaveBeenCalled();
    expect(table.get()).toEqual([]);
    expect(table.status("k1")).toBe("unknown");
    expect(table.status("k2")).toBe("unknown");
    expect(table.getTombstone("k2")).toBeUndefined();
  });

  it("should accept new entries after a reset", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.reset();
    table.set("k1", { key: "k1", name: "b" });
    expect(table.get("k1")).toEqual({ key: "k1", name: "b" });
  });

  it("should not restore the value of a set rolled back after a reset", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    const rollback = table.set("k1", { key: "k1", name: "b" });
    table.reset();
    rollback();
    expect(table.status("k1")).toBe("unknown");
  });

  it("should not restore the tombstone of a set rolled back after a reset", () => {
    const table = newTable();
    table.set("k1", { key: "k1", name: "a" });
    table.delete("k1");
    const rollback = table.set("k1", { key: "k1", name: "b" });
    table.reset();
    rollback();
    expect(table.status("k1")).toBe("unknown");
  });

  it("should not restore an entry whose delete is rolled back after a reset", () => {
    const fetch = vi.fn(async () => []);
    const table = new query.Table<string, Doc>({ ...TABLE_PARAMS, fetch });
    table.set("k1", { key: "k1", name: "a" });
    const rollback = table.delete("k1");
    table.reset();
    rollback();
    expect(table.status("k1")).toBe("unknown");
    expect(fetch).not.toHaveBeenCalled();
  });
});

describe("trim", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (key: string): Doc => ({ key, name: key });
  const newTable = () => new query.Table<string, Doc>(TABLE_PARAMS);

  it("should drop the least recently read entries first", () => {
    const table = newTable();
    table.set([doc("a"), doc("b"), doc("c")]);
    table.get("a");
    table.trim(table.size);
    expect(table.trim(1)).toEqual(["b", "c"]);
    expect(table.keys()).toEqual(["a"]);
  });

  it("should keep the entries a holder or a keyed subscriber needs", () => {
    const table = newTable();
    table.set([doc("a"), doc("b"), doc("c")]);
    table.hold({ held: () => ["a"] });
    table.subscribe(vi.fn(), "b");
    table.trim(table.size);
    expect(table.trim(0)).toEqual(["c"]);
    expect(table.size).toBe(2);
  });

  it("should drop silently and tell each holder what dropped", () => {
    const table = newTable();
    table.set([doc("a"), doc("b")]);
    const subscriber = vi.fn();
    table.subscribeBatch(subscriber);
    const drop = vi.fn();
    table.hold({ held: () => [], drop });
    const version = table.version();
    table.trim(table.size);
    table.trim(1);
    expect(subscriber).not.toHaveBeenCalled();
    expect(table.version()).toBe(version);
    expect(table.status("a")).toBe("unknown");
    expect(drop).toHaveBeenCalledWith(new Set(["a"]));
  });

  it("should stop keeping entries once the holder releases them", () => {
    const table = newTable();
    table.set([doc("a")]);
    const release = table.hold({ held: () => ["a"] });
    release();
    table.trim(table.size);
    expect(table.trim(0)).toEqual(["a"]);
  });

  it("should keep the entries read or written since the last trim", () => {
    const table = newTable();
    table.set([doc("a"), doc("b")]);
    table.trim(table.size);
    table.set(doc("c"));
    table.get("a");
    expect(table.trim(0)).toEqual(["b"]);
  });

  it("should keep the unchanged records a fetch ingests since the last trim", () => {
    const table = newTable();
    table.set([doc("a"), doc("b")]);
    table.trim(table.size);
    table.ingest([doc("a"), doc("c")]);
    expect(table.trim(0)).toEqual(["b"]);
  });

  it("should not let an older fetch restore a dropped entry", async () => {
    const table = newTable();
    await table.track(async (since) => {
      table.set({ key: "a", name: "new" });
      table.trim(table.size);
      table.trim(0);
      table.trim(0);
      table.ingest([{ key: "a", name: "old" }], { since });
    });
    expect(table.get("a")).toBeUndefined();
  });

  it("should forget a dropped entry's stamp once no older fetch runs", async () => {
    const table = newTable();
    let stale = 0;
    await table.track(async (since) => {
      stale = since;
      table.set({ key: "a", name: "new" });
      table.trim(table.size);
      table.trim(0);
    });
    table.trim(0);
    table.ingest([{ key: "a", name: "old" }], { since: stale });
    expect(table.get("a")).toEqual({ key: "a", name: "old" });
  });

  it("should forget a dropped entry's stamp with no trim after its fetch", async () => {
    const table = newTable();
    let stale = 0;
    await table.track(async (since) => {
      stale = since;
      table.set({ key: "a", name: "new" });
      table.drop(["a"]);
    });
    table.ingest([{ key: "a", name: "old" }], { since: stale });
    expect(table.get("a")).toEqual({ key: "a", name: "old" });
  });

  it("should forget a dropped entry's stamp once a failed fetch settles", async () => {
    const table = newTable();
    let stale = 0;
    await expect(
      table.track(async (since) => {
        stale = since;
        table.set({ key: "a", name: "new" });
        table.trim(table.size);
        table.trim(0);
        throw new Error("fetch failed");
      }),
    ).rejects.toThrow("fetch failed");
    table.trim(0);
    table.ingest([{ key: "a", name: "old" }], { since: stale });
    expect(table.get("a")).toEqual({ key: "a", name: "old" });
  });

  it("should keep a dropped entry's stamp while an older fetch runs", async () => {
    const table = newTable();
    let finishOlder = () => {};
    const older = table.track(async (since) => {
      await new Promise<void>((resolve) => (finishOlder = resolve));
      table.ingest([{ key: "a", name: "old" }], { since });
    });
    table.set({ key: "a", name: "new" });
    table.trim(table.size);
    table.trim(0);
    await table.track(async () => {});
    table.trim(0);
    finishOlder();
    await older;
    expect(table.get("a")).toBeUndefined();
  });

  it("should drop nothing at or under the size", () => {
    const table = newTable();
    table.set([doc("a")]);
    expect(table.trim(1)).toEqual([]);
  });
});

describe("drop", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (key: string): Doc => ({ key, name: key });
  const newTable = () => new query.Table<string, Doc>(TABLE_PARAMS);

  it("should drop the given entries silently and tell each holder", () => {
    const table = newTable();
    table.set([doc("a"), doc("b")]);
    const subscriber = vi.fn();
    table.subscribeBatch(subscriber);
    const drop = vi.fn();
    table.hold({ held: () => [], drop });
    const version = table.version();
    table.drop(["a"]);
    expect(table.keys()).toEqual(["b"]);
    expect(table.status("a")).toBe("unknown");
    expect(subscriber).not.toHaveBeenCalled();
    expect(table.version()).toBe(version);
    expect(drop).toHaveBeenCalledWith(new Set(["a"]));
  });

  it("should skip a key the table does not hold", () => {
    const table = newTable();
    table.set([doc("a")]);
    const drop = vi.fn();
    table.hold({ held: () => [], drop });
    table.drop(["a", "missing"]);
    expect(drop).toHaveBeenCalledWith(new Set(["a"]));
  });

  it("should not tell the holders when nothing drops", () => {
    const table = newTable();
    table.set([doc("a")]);
    const drop = vi.fn();
    table.hold({ held: () => [], drop });
    table.drop(["missing"]);
    table.drop([]);
    expect(drop).not.toHaveBeenCalled();
    expect(table.keys()).toEqual(["a"]);
  });

  it("should not let an older fetch restore a dropped entry", async () => {
    const table = newTable();
    await table.track(async (since) => {
      table.set({ key: "a", name: "new" });
      table.drop(["a"]);
      table.ingest([{ key: "a", name: "old" }], { since });
    });
    expect(table.get("a")).toBeUndefined();
  });

  it("should not let an older fetch restore a dropped entry that a frame wrote", async () => {
    const table = newTable();
    await table.track(async (since) => {
      table.mirrorSet("a", { key: "a", name: "new" }, 5);
      table.drop(["a"]);
      table.ingest([{ key: "a", name: "old" }], { since, seq: 4 });
    });
    expect(table.get("a")).toBeUndefined();
  });
});

describe("written", () => {
  interface Doc extends record.Keyed<string> {
    key: string;
    name: string;
  }
  const doc = (key: string, name = key): Doc => ({ key, name });
  const held = () => {
    const table = new query.Table<string, Doc>(TABLE_PARAMS);
    const written = vi.fn();
    const release = table.hold({ held: () => [], written });
    return { table, written, release };
  };

  it("should tell each holder of a set once, with every key it wrote", () => {
    const { table, written } = held();
    table.set("a", doc("a"));
    table.set([doc("b"), doc("c")]);
    expect(written.mock.calls).toEqual([[["a"]], [["b", "c"]]]);
  });

  it("should tell each holder of a set that leaves the record as it was", () => {
    const { table, written } = held();
    table.set("a", doc("a"));
    const subscriber = vi.fn();
    table.subscribeBatch(subscriber);
    written.mockClear();
    table.set("a", doc("a"));
    expect(subscriber).not.toHaveBeenCalled();
    expect(written).toHaveBeenCalledExactlyOnceWith(["a"]);
  });

  it("should tell each holder of a stamped write", () => {
    const { table, written } = held();
    table.set("a", doc("a"));
    written.mockClear();
    table.stampWrite("a");
    expect(written).toHaveBeenCalledExactlyOnceWith(["a"]);
  });

  it("should tell each holder of a delete rollback that restores a record", () => {
    const { table, written } = held();
    table.set("a", doc("a"));
    const rollback = table.delete("a");
    written.mockClear();
    rollback();
    expect(table.get("a")).toEqual(doc("a"));
    expect(written).toHaveBeenCalledExactlyOnceWith(["a"]);
  });

  it("should tell each holder of the writes of a batch once, after its events", () => {
    const { table, written } = held();
    table.set([doc("a"), doc("b")]);
    written.mockClear();
    const order: string[] = [];
    table.subscribeBatch(() => order.push("events"));
    written.mockImplementation(() => order.push("written"));
    table.batch(() => {
      table.mirrorSet("a", doc("a", "x"));
      table.mirrorSet("b", doc("b", "y"));
      table.stampWrite("a");
    });
    expect(written).toHaveBeenCalledExactlyOnceWith(["a", "b"]);
    expect(order).toEqual(["events", "written"]);
  });

  it("should not tell the holders of a key the table does not hold", () => {
    const { table, written } = held();
    table.stampWrite("missing");
    table.set("a", () => undefined);
    expect(written).not.toHaveBeenCalled();
  });

  it("should not tell a released holder", () => {
    const { table, written, release } = held();
    release();
    table.set("a", doc("a"));
    expect(written).not.toHaveBeenCalled();
  });

  it("should not tell the holders of an ingest", () => {
    const { table, written } = held();
    table.ingest([doc("a")]);
    expect(written).not.toHaveBeenCalled();
  });
});

describe("a write that runs again after its commit", () => {
  const doc = (value: string) => ({ key: "k1", value });
  const createTable = () =>
    new query.Table<string, { key: string; value: string }>({
      name: "docs",
      onError: vi.fn(),
    });

  // Writes the doc, runs during with the stamp held, then writes the doc again.
  const writeAround = async (
    table: ReturnType<typeof createTable>,
    during: () => void | Promise<void>,
  ) => {
    table.set(doc("ours"));
    await table.track(async (since) => {
      await during();
      table.rewrite(since, () => table.set(doc("ours")));
    });
  };

  it("should replace an older read that landed in between", async () => {
    const table = createTable();
    await writeAround(table, () => {
      table.ingest(doc("old"), { mode: "set" });
      expect(table.get("k1")).toEqual(doc("old"));
    });
    expect(table.get("k1")).toEqual(doc("ours"));
  });

  it("should restore a key that an older read missed", async () => {
    const table = createTable();
    await writeAround(table, async () => {
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
      expect(table.get("k1")).toBeUndefined();
    });
    expect(table.get("k1")).toEqual(doc("ours"));
  });

  it("should keep a delete from the stream after an older read missed the key", async () => {
    const table = createTable();
    await writeAround(table, async () => {
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
      table.mirrorDelete(["k1"]);
    });
    expect(table.get("k1")).toBeUndefined();
  });

  it("should keep a delete that a read found after a set from the stream", async () => {
    const table = createTable();
    await writeAround(table, async () => {
      table.mirrorSet("k1", doc("theirs"), 2);
      await table.track(async (since) => table.ingestDeletes(["k1"], since));
    });
    expect(table.get("k1")).toBeUndefined();
  });

  it.each([undefined, 2])(
    "should keep a set from the stream with seq %s",
    async (seq) => {
      const table = createTable();
      await writeAround(table, () => table.mirrorSet("k1", doc("theirs"), seq));
      expect(table.get("k1")).toEqual(doc("theirs"));
    },
  );

  it("should keep a later write of this client", async () => {
    const table = createTable();
    await writeAround(table, () => {
      table.set("k1", doc("later"));
    });
    expect(table.get("k1")).toEqual(doc("later"));
  });

  it("should delete a key that the stream set with no delete before it", async () => {
    const table = createTable();
    table.set(doc("ours"));
    await table.track(async (since) => {
      table.mirrorSet("k1", doc("ours"), 1);
      table.rewrite(since, () => table.delete("k1"));
    });
    expect(table.get("k1")).toBeUndefined();
  });

  it("should write nothing after a reset", async () => {
    const table = createTable();
    await writeAround(table, () => table.reset());
    expect(table.get("k1")).toBeUndefined();
  });

  it("should apply every write of one key", async () => {
    const table = createTable();
    table.set(doc("a"));
    await table.track(async (since) => {
      table.rewrite(since, () => {
        table.set("k1", doc("b"));
        table.set("k1", (p) => p && { ...p, value: `${p.value}c` });
      });
    });
    expect(table.get("k1")).toEqual(doc("bc"));
  });
});
