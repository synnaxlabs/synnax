// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { z } from "zod";

import { zod } from "@/zod";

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

/** @returns the schema of an order that sorts by one of the given fields. */
export const orderZ = <F extends z.ZodType>(field: F) =>
  z.object({
    /**
     * field is the field to sort by. Records with equal values sort in storage order.
     */
    field,
    /** descending sorts from the greatest value to the least. */
    descending: z.boolean().default(false),
  });

/**
 * @returns the schema of a retrieve request: an optional where, the given options, and
 * an optional limit. It rejects unknown keys.
 */
export const requestZ = <W extends z.ZodType, S extends z.core.$ZodShape>(
  where: W,
  options: S,
) =>
  z.strictObject({
    /** where selects the records to retrieve. An absent where selects all of them. */
    where: where.optional(),
    ...options,
    /** limit is the most records to return. */
    limit: z.uint32().optional(),
  });

/**
 * @returns the schema of a retrieve response: the given records, and the number of the
 * last commit that the retrieve reads.
 */
export const responseZ = <S extends z.core.$ZodShape>(records: S) =>
  z.object({
    ...records,
    /**
     * seq is the number of the last commit that the retrieve reads. The response holds
     * each action batch with a seq at or below it.
     */
    seq: z.int().nonnegative().default(0),
  });
