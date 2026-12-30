// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { hasMark, mark } from "@/zod/mark";
import { unwrap } from "@/zod/util";

const TRIMMED_SYMBOL = "synnax.zod.trimmed";

/**
 * Marks a text schema whose value a form saves without the whitespace at its ends, such
 * as a name. The schema itself still accepts and returns such whitespace. The form
 * trims a write to the field itself, not a write of a list or an object that holds it.
 * The mark carries through wrappers, such as optional, and through later checks, such
 * as min.
 */
export const trimmed = <S extends z.ZodType>(schema: S): S =>
  mark(schema, TRIMMED_SYMBOL);

/** @returns whether {@link trimmed} marked the schema or what it wraps. */
export const isTrimmed = (schema: z.ZodType): boolean =>
  hasMark(schema, TRIMMED_SYMBOL) || hasMark(unwrap(schema), TRIMMED_SYMBOL);
