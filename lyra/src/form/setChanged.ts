// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, deep, narrow } from "@synnaxlabs/x";

import type { ContextValue } from "@/form/Context";

type Writer = Pick<ContextValue, "batch" | "set" | "remove" | "value">;

// The path part that names the entry with the key in the list the form holds now, or
// null when the list lacks it. A key that reads as the index of another entry names
// its entry by index.
const entryPart = (list: unknown, key: string): string | null => {
  if (!Array.isArray(list)) return key;
  const i = list.findIndex((entry) => narrow.isPlainObject(entry) && entry.key === key);
  if (i === -1) return null;
  return deep.get(list, key) === list[i] ? key : String(i);
};

const write = (
  ctx: Writer,
  path: deep.Path<unknown>,
  prev: unknown,
  next: unknown,
): void => {
  if (prev === next) return;
  if (array.isKeyed(prev) && array.isKeyed(next)) {
    const keys = next.map(({ key }) => key);
    if (
      array.equal(
        prev.map(({ key }) => key),
        keys,
      )
    ) {
      const list = deep.get(ctx.value(), String(path));
      for (const [i, entry] of next.entries()) {
        const part = entryPart(list, entry.key);
        if (part != null) write(ctx, path[part], prev[i], entry);
      }
      return;
    }
  }
  // A union member with another variant is set whole, since a patch of its type alone
  // names a variant that lacks its fields.
  if (
    narrow.isPlainObject(prev) &&
    narrow.isPlainObject(next) &&
    prev.type === next.type
  ) {
    for (const key of Object.keys(next)) write(ctx, path[key], prev[key], next[key]);
    for (const key of Object.keys(prev)) if (!(key in next)) ctx.remove(path[key]);
    return;
  }
  if (!deep.equal(prev, next)) ctx.set(path, next);
};

/**
 * Sets at the path, as one batch, only the values in next that differ from base, and
 * removes the fields of base that next lacks. A form value that changed after base was
 * read keeps its change unless next changes it too. Lists of keyed entries with the
 * same keys in the same order compare entry by entry, and objects with the same `type`
 * compare field by field. Other values that differ are set whole.
 */
export const setChanged = (
  ctx: Writer,
  path: deep.Target<unknown>,
  base: unknown,
  next: unknown,
): void => ctx.batch(() => write(ctx, deep.widen<unknown>(path), base, next));
