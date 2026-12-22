// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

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
  Object.assign(schema, { [SENSITIVE_SYMBOL]: true });

// A check such as min clones its schema without the mark, so the parents count too.
const isSensitive = (schema: z.core.$ZodType): boolean =>
  SENSITIVE_SYMBOL in schema ||
  (schema._zod.parent != null && isSensitive(schema._zod.parent));

/** Returns schema and each schema it can check the same value with. */
const expand = (schema: z.core.$ZodType): z.core.$ZodType[] => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  switch (def.type) {
    case "lazy":
      return [schema, ...expand(def.getter())];
    case "pipe":
      return [schema, ...expand(def.in), ...expand(def.out)];
    case "union":
      return [schema, ...def.options.flatMap(expand)];
    case "intersection":
      return [schema, ...expand(def.left), ...expand(def.right)];
    default:
      return "innerType" in def ? [schema, ...expand(def.innerType)] : [schema];
  }
};

/** Returns the schema that a container schema checks the value at key with. */
const childOf = (
  schema: z.core.$ZodType,
  key: string,
): z.core.$ZodType | null | undefined => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  switch (def.type) {
    case "object":
      return Object.hasOwn(def.shape, key) ? def.shape[key] : def.catchall;
    case "record":
      return def.valueType;
    case "array":
      return def.element;
    case "tuple":
      return def.items[Number(key)] ?? def.rest;
    default:
      return undefined;
  }
};

const holdsSensitive = (schema: z.core.$ZodType): boolean => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  return (
    def.type === "object" &&
    Object.values(def.shape).some((field) => expand(field).some(isSensitive))
  );
};

const CONTAINERS = new Set<string>(["object", "record", "array", "tuple"]);

const redactAll = (candidates: z.core.$ZodType[], value: unknown): unknown => {
  if (value == null) return value;
  const schemas = candidates.flatMap(expand);
  if (schemas.some(isSensitive)) return REDACTED;
  if (typeof value !== "object") return value;
  const containers = schemas.filter((s) => CONTAINERS.has(s._zod.def.type));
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
