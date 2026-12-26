// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { narrow } from "@/narrow";

/** Zod schema for validating record keys. */
export const keyZ = z.union([z.string(), z.number()]);

/** Represents valid key types for record objects. Can be either a string or number. */
export type Key = z.infer<typeof keyZ>;

/**
 * Zod schema for validating unknown records. Accepts objects with string or number keys
 * and unknown values.
 */
export const unknownZ = () => z.record(keyZ, z.unknown());

/**
 * A record with unknown values and string or number keys.
 */
export interface Unknown extends z.infer<ReturnType<typeof unknownZ>> {}

/** Interface for objects that have a key property. */
export interface Keyed<K extends Key = Key> {
  key: K;
}

/** Interface for objects that have both a key and a name property. */
export interface KeyedNamed<K extends Key = string> {
  key: K;
  /** The display name for this object */
  name: string;
}

/** Type representing the entries of a record as an array of key-value tuples. */
export type Entries<T> = Array<
  {
    [K in keyof T]: [K, T[K]];
  }[keyof T]
>;

/**
 * A type-safe wrapper around Object.entries().
 * @returns An array of [key, value] tuples
 *
 * @example
 * ```typescript
 * const obj = { a: 1, b: "hello" };
 * const entries = record.entries(obj);
 * // Result: [["a", 1], ["b", "hello"]]
 * ```
 */
export const entries = <T extends Record<Key, unknown>>(obj: T): Entries<T> =>
  Object.entries(obj) as Entries<T>;

/**
 * Reads the keys of a record, keeping their type instead of widening to `string`. Only
 * correct when the object carries no properties beyond the ones its type declares.
 *
 * @example record.keys({ a: 1, b: 2 }) // typed Array<"a" | "b">
 */
export const keys = <T extends Record<Key, unknown>>(obj: T): Array<keyof T> =>
  Object.keys(obj);

/**
 * Maps over the entries of a record, applying a transformation function to each value.
 * @param fn - A function that transforms each value. Receives the value and key as
 * parameters.
 * @returns A new record with the same keys but transformed values
 *
 * @example
 * ```typescript
 * const obj = { a: 1, b: 2, c: 3 };
 * const doubled = record.map(obj, (value, key) => value * 2);
 * // Result: { a: 2, b: 4, c: 6 }
 * ```
 */
export const map = <T extends Record<Key, unknown>, U>(
  obj: T,
  fn: (value: T[keyof T], key: keyof T) => U,
): { [K in keyof T]: U } =>
  Object.fromEntries(entries(obj).map(([key, value]) => [key, fn(value, key)])) as {
    [K in keyof T]: U;
  };

/**
 * @param obj - The record object to purge
 * @returns A new record with undefined values removed. Null values stay.
 *
 * @example
 * ```typescript
 * const obj = { a: 1, b: undefined, c: null, d: "hello" };
 * const purged = record.purgeUndefined(obj);
 * // Result: { a: 1, c: null, d: "hello" }
 * ```
 */
export const purgeUndefined = <T extends Record<Key, unknown>>(obj: T): T =>
  Object.fromEntries(entries(obj).filter(([_, value]) => value !== undefined)) as T;

/**
 * Removes keys from a shallow copy of an object. The original object stays unchanged.
 * @returns A new object with the specified keys removed
 *
 * @example
 * ```typescript
 * const obj = { a: 1, b: 2, c: 3 };
 * const omitted = record.omit(obj, "b", "c");
 * // Result: { a: 1 }
 * ```
 */
export const omit = <T, K extends keyof T>(obj: T, ...keys: K[]): Omit<T, K> => {
  const result = { ...obj };
  for (const key of keys) delete result[key];
  return result;
};

export interface NullishToEmpty {
  (): z.ZodDefault<z.ZodType<Unknown, Unknown | null>>;
  <K extends z.ZodType<Key>, V extends z.ZodType>(
    key: K,
    value: V,
  ): z.ZodDefault<
    z.ZodType<Record<z.infer<K>, z.infer<V>>, Record<z.infer<K>, z.input<V>> | null>
  >;
}

/**
 * For required JSON/record fields: coerces null/undefined to empty object {}. Use when
 * the record must always be present and iterable.
 *
 * - null → {}
 * - undefined → {}
 * - {} → {}
 * - {data} → {data}
 *
 * Without arguments the value type is unknown. Pass key and value zod schemas to type
 * the resulting record (e.g. for `map<string, Color>` fields).
 */
export const nullishToEmpty = ((key?: z.ZodType, value?: z.ZodType) => {
  if (key === undefined || value === undefined)
    return z
      .union([z.null().transform<Unknown>(() => ({})), unknownZ()])
      .default(() => ({}));
  return z
    .union([z.null().transform(() => ({})), z.record(key as z.ZodType<Key>, value)])
    .default(() => ({}));
}) as NullishToEmpty;

/** A completely empty record */
export type Empty = Record<never, never>;

const keyOf = (entry: unknown): unknown => {
  if (typeof entry === "string") return entry;
  return narrow.isObject(entry) ? entry.key : undefined;
};

interface Found {
  /** indexes holds where each key was. The list can change, so each use checks it. */
  indexes: Map<unknown, number>;
  /** read is how many entries the searches have read. */
  read: number;
}

const FOUND = new WeakMap<readonly unknown[], Found>();

/**
 * Finds the entry with the given key in a list whose entries have one key each. An
 * entry that is a string is its own key. The searches of one list read each entry once
 * and remember where it is, which matters when an entry is slow to read, as in an Immer
 * draft.
 * @returns the index of the entry, or -1 if the list has none.
 */
export const indexOfKey = (list: readonly unknown[], key: string): number => {
  let found = FOUND.get(list);
  if (found == null) {
    found = { indexes: new Map(), read: 0 };
    FOUND.set(list, found);
  }
  const { indexes } = found;
  const known = indexes.get(key);
  if (known != null && keyOf(list[known]) === key) return known;
  while (found.read < list.length) {
    const i = found.read++;
    const read = keyOf(list[i]);
    if (!indexes.has(read)) indexes.set(read, i);
    if (read === key) return i;
  }
  // The entry can have moved since a search read it.
  const index = list.findIndex((entry) => keyOf(entry) === key);
  if (index >= 0) indexes.set(key, index);
  return index;
};
