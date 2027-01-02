// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

/** Puts a mark on the schema, which {@link hasMark} finds. */
export const mark = <S extends z.ZodType>(schema: S, symbol: string): S =>
  Object.assign(schema, { [symbol]: true });

/**
 * @returns whether the schema has the mark. A check such as min clones its schema
 * without the mark, so the parents count too.
 */
export const hasMark = (schema: z.core.$ZodType, symbol: string): boolean =>
  symbol in schema ||
  (schema._zod.parent != null && hasMark(schema._zod.parent, symbol));
