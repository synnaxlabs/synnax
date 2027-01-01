// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { deep } from "@/deep";
import { narrow } from "@/narrow";
import { guards } from "@/patch/convert";
import type { Action } from "@/patch/patch";
import { zod } from "@/zod";

interface Entry extends Record<string, unknown> {
  key: string;
}

const isKeyedList = (value: unknown): value is Entry[] => {
  if (!Array.isArray(value)) return false;
  const keys = new Set<string>();
  for (const entry of value) {
    if (!narrow.isPlainObject(entry) || typeof entry.key !== "string") return false;
    if (entry.key === "" || keys.has(entry.key)) return false;
    keys.add(entry.key);
  }
  return true;
};

/**
 * @returns the keys of the longest run of keys, in their order, whose indices in
 * `index` increase. Those entries keep their place, and the others move.
 */
const inOrder = (keys: string[], index: Map<string, number>): Set<string> => {
  const at = keys.map((key) => index.get(key) ?? 0);
  // tails[l] is the position in keys of the smallest last index of a run of length l+1.
  const tails: number[] = [];
  const before: number[] = [];
  for (const [i, value] of at.entries()) {
    let lo = 0;
    let hi = tails.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if ((at[tails[mid] ?? 0] ?? 0) < value) lo = mid + 1;
      else hi = mid;
    }
    before[i] = lo > 0 ? (tails[lo - 1] ?? -1) : -1;
    tails[lo] = i;
  }
  const run = new Set<string>();
  for (let i = tails.at(-1) ?? -1; i >= 0; i = before[i] ?? -1) run.add(keys[i] ?? "");
  return run;
};

/**
 * Lists the actions that turn base into next and touch only what differs, so a
 * concurrent edit to another field survives. Objects compare field by field, and a
 * field that next does not hold is removed. A keyed list, whose entries are objects
 * with unique, non-empty string keys, compares entry by entry: it removes and inserts
 * entries by key, moves only the entries outside the longest run that keeps its
 * order, and compares a kept entry field by field at its key. A record compares entry
 * by entry, and sets each entry that differs whole, since a path cannot go into one.
 * Any other value that differs is set whole, as is an object whose discriminated union
 * changes member.
 *
 * @param schema - The schema of base and next, which decides the guards of each action.
 * @throws {Error} if the schema does not contain a path that differs.
 */
export const diff = (schema: z.ZodType, base: unknown, next: unknown): Action[] => {
  const actions: Action[] = [];
  const guardsAt = (path: string[]) => guards(schema, path, base);
  const isDiscriminator = (path: string[]): boolean =>
    guardsAt(path).some((guard) => deep.equal(guard.path, path));
  const set = (path: string[], value: unknown): void => {
    actions.push({ type: "set", set: { path, value, guards: guardsAt(path) } });
  };
  const walkList = (path: string[], prev: Entry[], cur: Entry[]): void => {
    const curKeys = new Set(cur.map(({ key }) => key));
    for (const { key } of prev)
      if (!curKeys.has(key))
        actions.push({
          type: "remove",
          remove: { path, key, guards: guardsAt([...path, key]) },
        });
    const prevIndex = new Map(prev.map((e, i) => [e.key, i]));
    const kept = inOrder(
      cur.filter(({ key }) => prevIndex.has(key)).map(({ key }) => key),
      prevIndex,
    );
    let after: string | undefined;
    for (const entry of cur) {
      const { key } = entry;
      const i = prevIndex.get(key);
      if (i == null)
        actions.push({
          type: "insert",
          insert: { path, value: entry, after, guards: guardsAt(path) },
        });
      else {
        if (!kept.has(key))
          actions.push({
            type: "move",
            move: { path, key, after, guards: guardsAt(path) },
          });
        walk([...path, key], prev[i], entry);
      }
      after = key;
    }
  };
  const isRecord = (path: string[]): boolean => {
    const field = zod.getFieldSchema(schema, path, { optional: true, values: base });
    return field != null && zod.unwrap(field)._zod.def.type === "record";
  };
  const walk = (path: string[], prev: unknown, cur: unknown): void => {
    if (deep.equal(prev, cur)) return;
    if (isKeyedList(prev) && isKeyedList(cur)) {
      walkList(path, prev, cur);
      return;
    }
    if (!narrow.isPlainObject(prev) || !narrow.isPlainObject(cur)) {
      set(path, cur);
      return;
    }
    if (isRecord(path)) {
      for (const key of new Set([...Object.keys(prev), ...Object.keys(cur)])) {
        const child = [...path, key];
        if (cur[key] === undefined)
          actions.push({
            type: "remove",
            remove: { path, key, guards: guardsAt(child) },
          });
        else if (!deep.equal(prev[key], cur[key])) set(child, cur[key]);
      }
      return;
    }
    const changesMember = Object.keys(prev).some(
      (key) => !deep.equal(prev[key], cur[key]) && isDiscriminator([...path, key]),
    );
    if (changesMember) {
      set(path, cur);
      return;
    }
    for (const key of new Set([...Object.keys(prev), ...Object.keys(cur)])) {
      const child = [...path, key];
      if (cur[key] !== undefined) walk(child, prev[key], cur[key]);
      else if (prev[key] !== undefined)
        actions.push({
          type: "remove",
          remove: { path, key, guards: guardsAt(child) },
        });
    }
  };
  walk([], base, next);
  return actions;
};
