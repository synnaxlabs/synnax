// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useRef } from "react";

interface Entry<I, V> {
  item: I;
  value: V;
}

interface Cache<I, V> {
  items: readonly I[];
  values: V[];
  entries: Map<string, Entry<I, V>>;
}

/**
 * Maps each item to a value, and keeps the value made for a key while `areEqual`
 * accepts the next item of that key against the item that made it. The list keeps its
 * identity while every value does, so a caller can skip the items that stayed the same.
 * `create` must be a pure function of its item.
 * @param items - The items to map.
 * @param keyOf - Returns the key that matches an item to the item before it.
 * @param areEqual - Returns true when the next item makes the same value as the last.
 * @param create - Makes the value of an item.
 * @returns The value of each item, in the order of the items.
 */
export const useMemoEach = <I, V>(
  items: readonly I[],
  keyOf: (item: I) => string,
  areEqual: (prev: I, next: I) => boolean,
  create: (item: I) => V,
): V[] => {
  "use no memo"; // Reads a ref in render. An entry holds for any render with its item.
  const ref = useRef<Cache<I, V>>(null);
  /* eslint-disable synnax/react-compiler */
  const prev = ref.current;
  if (prev != null && prev.items === items) return prev.values;
  const entries = new Map<string, Entry<I, V>>();
  const values = items.map((item) => {
    const key = keyOf(item);
    const entry = prev?.entries.get(key);
    const kept =
      entry != null && areEqual(entry.item, item)
        ? entry
        : { item, value: create(item) };
    entries.set(key, kept);
    return kept.value;
  });
  const same =
    prev != null &&
    prev.values.length === values.length &&
    values.every((v, i) => v === prev.values[i]);
  ref.current = { items, values: same ? prev.values : values, entries };
  return ref.current.values;
  /* eslint-enable synnax/react-compiler */
};
