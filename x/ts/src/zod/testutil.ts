// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { zod } from "@/zod";

/** @returns e as a ParseError, or throws when it is not one. */
export const asParseError = (e: unknown): zod.ParseError => {
  if (!zod.ParseError.matches(e)) throw new Error("expected ParseError", { cause: e });
  return e as zod.ParseError;
};

/** @returns the ParseError that parsing value with schema throws. */
export const parseExpectingError = (
  schema: z.ZodType,
  value: unknown,
  opts?: zod.ParseOptions,
): zod.ParseError => {
  try {
    zod.parse(schema, value, opts);
  } catch (e) {
    return asParseError(e);
  }
  throw new Error("expected parse to throw");
};
