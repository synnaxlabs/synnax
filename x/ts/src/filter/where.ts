// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { zod } from "@/zod";

/** Tree is the part of a Where that nests other Wheres. */
export interface Tree<W> {
  and?: W[];
  or?: W[];
  not?: W;
}

/**
 * BareChecks maps each bare line B of a Where to the function that checks its operator
 * against the record field of the same name.
 */
export type BareChecks<R, W, B extends keyof W & keyof R> = {
  [P in B]: (op: NonNullable<W[P]>, value: NonNullable<R[P]>) => boolean;
};

/**
 * Lines maps each typed line K of a Where to the function that checks it against a
 * record, or to null when only the Core can check it.
 */
export type Lines<R, W, K extends keyof W> = {
  [P in K]: ((record: R, value: NonNullable<W[P]>) => boolean) | null;
};

/** A Matcher checks a Where against a record. */
export interface Matcher<R, W, K extends keyof W> {
  /**
   * @returns whether the record matches where. An absent where matches every record.
   * @throws {Error} if where is server-computed, since only the Core can check it.
   */
  matches: (lines: Lines<R, W, K>, record: R, where?: W) => boolean;
  /**
   * @returns whether only the Core can check where, because it holds a regex or a line
   * whose entry in lines is null. An absent where is not server-computed.
   */
  serverComputed: (lines: Lines<R, W, K>, where?: W) => boolean;
}

const holdsRegex = (op: unknown): boolean =>
  typeof op === "object" && op != null && "regex" in op && op.regex != null;

/**
 * @returns a matcher for a Where whose bare lines B are the keys of bare. A record
 * field that is absent matches no operator, and a bare line that holds a regex is
 * server-computed. The typed lines K are checked by the lines given to each call.
 */
export const createMatcher = <
  R,
  W extends Tree<W>,
  B extends keyof W & keyof R,
  K extends keyof W = never,
>(
  bare: BareChecks<R, W, B>,
): Matcher<R, W, K> => {
  const matchesBare = <P extends B>(line: P, record: R, where: W): boolean => {
    const op = where[line];
    if (op == null) return true;
    const value = record[line];
    return value != null && bare[line](op, value);
  };
  const matchesLine = <P extends K>(
    lines: Lines<R, W, K>,
    line: P,
    record: R,
    where: W,
  ): boolean => {
    const value = where[line];
    if (value == null) return true;
    const check = lines[line];
    if (check == null) throw new Error(`only the Core can check ${String(line)}`);
    return check(record, value);
  };
  const matches = (lines: Lines<R, W, K>, record: R, where?: W): boolean => {
    if (where == null) return true;
    if (where.and != null && !where.and.every((w) => matches(lines, record, w)))
      return false;
    if (where.or != null && !where.or.some((w) => matches(lines, record, w)))
      return false;
    if (where.not != null && matches(lines, record, where.not)) return false;
    for (const line in bare) if (!matchesBare(line, record, where)) return false;
    for (const line in lines)
      if (!matchesLine(lines, line, record, where)) return false;
    return true;
  };
  const serverComputed = (lines: Lines<R, W, K>, where?: W): boolean => {
    if (where == null) return false;
    if (where.and?.some((w) => serverComputed(lines, w)) === true) return true;
    if (where.or?.some((w) => serverComputed(lines, w)) === true) return true;
    if (where.not != null && serverComputed(lines, where.not)) return true;
    for (const line in bare) if (holdsRegex(where[line])) return true;
    for (const line in lines)
      if (where[line] != null && lines[line] == null) return true;
    return false;
  };
  return { matches, serverComputed };
};

/**
 * @returns the schema of a Where: the given lines beside and, or, and not, which read
 * self. It rejects unknown keys, so a stale line fails instead of selecting every
 * record.
 */
export const whereZ = <S extends z.core.$ZodShape, W>(
  lines: S,
  self: () => z.ZodType<W>,
) =>
  z.strictObject({
    /** and matches when every child matches. */
    get and() {
      return zod.nullToUndefined(self().array());
    },
    /** or matches when any child matches. */
    get or() {
      return zod.nullToUndefined(self().array());
    },
    /** not matches when the child does not match. */
    get not() {
      return self().optional();
    },
    ...lines,
  });

/**
 * @returns the schema that reads a WhereInput: the given inputs beside and, or, and
 * not, which read self.
 */
export const whereInputZ = <S extends z.core.$ZodShape, W, WI>(
  inputs: S,
  self: () => z.ZodType<W, WI>,
) =>
  z.strictObject({
    get and() {
      return self().array().exactOptional();
    },
    get or() {
      return self().array().exactOptional();
    },
    get not() {
      return self().exactOptional();
    },
    ...inputs,
  });

/**
 * @returns the shape that reads and, or, and not of a WhereInput, each of which nests
 * where.
 */
export const treeInputShape = <W, WI>(where: z.ZodType<W, WI>) => ({
  and: where.array().exactOptional(),
  or: where.array().exactOptional(),
  not: where.exactOptional(),
});

/** OrderBy finds and compares the positions of records in one order. */
export interface OrderBy<R, C> {
  /** @returns the position of record in the order. */
  cursor: (record: R) => C;
  /**
   * @returns a negative number if a comes before b, a positive number if after, and 0
   * if they hold the same value.
   * @throws {Error} if a or b holds no value for the order, which is named field.
   */
  compare: (a: C, b: C, field: string) => number;
}

/** Tiebreak orders positions that hold the same sort value by a second value. */
export interface Tiebreak<C, V> {
  /** field names the second value. */
  field: string;
  /** value reads the second value of a position. */
  value: (cursor: C) => V | undefined;
  /** compare orders two second values. */
  compare: (a: V, b: V) => number;
}

const compareValues = <C, V>(
  a: C,
  b: C,
  { field, value, compare }: Tiebreak<C, V>,
): number => {
  const x = value(a);
  const y = value(b);
  if (x == null || y == null) throw new Error(`a cursor has no ${field}`);
  return compare(x, y);
};

/**
 * @returns an order whose positions cursor finds. value reads the sort value of a
 * position, and compare orders two sort values. then orders positions whose sort values
 * are equal.
 */
export const orderBy = <R, C, V, T = never>(
  cursor: (record: R) => C,
  value: (cursor: C) => V | undefined,
  compare: (a: V, b: V) => number,
  then?: Tiebreak<C, T>,
): OrderBy<R, C> => ({
  cursor,
  compare: (a, b, field) => {
    const c = compareValues(a, b, { field, value, compare });
    return c === 0 && then != null ? compareValues(a, b, then) : c;
  },
});

/** Order selects an order by name, and whether to walk it backward. */
export interface Order<F extends string> {
  field: F;
  descending?: boolean;
}

/**
 * An Orderer finds the position of a record in an order, and compares two positions as
 * the Core walks them.
 */
export interface Orderer<R, C, F extends string> {
  /**
   * @returns the position of record in order, or in storage order when order is
   * absent.
   */
  cursor: (record: R, order?: Order<F>) => C;
  /**
   * Orders two positions as the Core walks them: by the order's field, then in storage
   * order, or in storage order alone when order is absent.
   *
   * @returns a negative number if a comes before b, a positive number if after, and 0
   * if they are the same position.
   * @throws {Error} if a or b holds no value for the order's field.
   */
  compareCursors: (a: C, b: C, order?: Order<F>) => number;
}

/**
 * @returns an orderer for the given orders, by name. key finds the position of a record
 * in storage order, and compareKeys orders two keys.
 */
export const createOrderer = <R, C extends { key: K }, K, F extends string>(
  key: (record: R) => C,
  compareKeys: (a: K, b: K) => number,
  orders: Record<F, OrderBy<R, C>>,
): Orderer<R, C, F> => ({
  cursor: (record, order) =>
    order == null ? key(record) : orders[order.field].cursor(record),
  compareCursors: (a, b, order) => {
    if (order == null) return compareKeys(a.key, b.key);
    const c =
      orders[order.field].compare(a, b, order.field) || compareKeys(a.key, b.key);
    return order.descending === true ? -c : c;
  },
});

const createShortcutZ = <K extends z.ZodType>(key: K) =>
  z.union([
    key.transform((key) => ({ where: { key: { eq: key } } })),
    z.string().transform((name) => ({ where: { name: { eq: name } } })),
    key.array().transform((keys) => ({ where: { key: { in: keys } } })),
    z
      .string()
      .array()
      .transform((names) => ({ where: { name: { in: names } } })),
  ]);

/** ShortcutZ is the schema that {@link shortcutZ} returns. */
export interface ShortcutZ<K extends z.ZodType> extends ReturnType<
  typeof createShortcutZ<K>
> {}

/**
 * @returns the schema that reads a key, a name, or a list of either into a request
 * whose where holds it. A list reads as keys only when every member is a key.
 */
export const shortcutZ: <K extends z.ZodType>(key: K) => ShortcutZ<K> = createShortcutZ;
