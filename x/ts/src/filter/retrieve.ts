// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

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
export const retrieveRequestZ = <W extends z.ZodType, S extends z.core.$ZodShape>(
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
export const retrieveResponseZ = <S extends z.core.$ZodShape>(records: S) =>
  z.object({
    ...records,
    /**
     * seq is the number of the last commit that the retrieve reads. The response holds
     * each action batch with a seq at or below it.
     */
    seq: z.int().nonnegative().default(0),
  });
