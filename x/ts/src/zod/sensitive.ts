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
import { childOf, expand, isContainer } from "@/zod/walk";

const SENSITIVE_SYMBOL = "synnax.zod.sensitive";

/** The text that replaces a sensitive value in a ParseError. */
const REDACTED = "[redacted]";

/**
 * Marks a schema whose values must not be shown, such as a password. A ParseError holds
 * "[redacted]" in place of each value that the schema checks, and of each field that an
 * object with a marked field does not know, which can be the same value under a wrong
 * name. The mark carries through wrappers, such as optional, and through later checks,
 * such as min.
 *
 * @example
 * const credentialsZ = z.object({
 *   username: z.string(),
 *   password: sensitive(z.string()),
 * });
 */
export const sensitive = <S extends z.ZodType>(schema: S): S =>
  mark(schema, SENSITIVE_SYMBOL);

const isSensitive = (schema: z.core.$ZodType): boolean =>
  hasMark(schema, SENSITIVE_SYMBOL);

const holdsSensitive = (schema: z.core.$ZodType): boolean => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  return (
    def.type === "object" &&
    Object.values(def.shape).some((field) => expand(field).some(isSensitive))
  );
};

const redactAll = (candidates: z.core.$ZodType[], value: unknown): unknown => {
  if (value == null) return value;
  const schemas = candidates.flatMap((s) => expand(s));
  if (schemas.some(isSensitive)) return REDACTED;
  if (typeof value !== "object") return value;
  const containers = schemas.filter(isContainer);
  if (containers.length === 0) return value;
  const hidesUnknown = containers.some(holdsSensitive);
  const changes = Object.entries(value).flatMap(([key, child]) => {
    const known = containers.map((s) => childOf(s, key)).filter((s) => s != null);
    const next =
      known.length === 0 && hidesUnknown && child != null
        ? REDACTED
        : redactAll(known, child);
    return next === child ? [] : [[key, next] as const];
  });
  if (changes.length === 0) return value;
  const copy = Array.isArray(value) ? [...value] : { ...value };
  return Object.assign(copy, Object.fromEntries(changes));
};

/**
 * Returns value with REDACTED in place of each value that `sensitive` hides. In a
 * union, a value is replaced when any option marks it. Returns value itself when it
 * holds nothing sensitive.
 */
export const redact = (schema: z.ZodType, value: unknown): unknown =>
  redactAll([schema], value);
