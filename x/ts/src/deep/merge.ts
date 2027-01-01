// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";
import {
  $ZodDefault,
  $ZodIntersection,
  $ZodNullable,
  $ZodObject,
  $ZodOptional,
  $ZodPipe,
  $ZodPrefault,
  $ZodReadonly,
  $ZodTransform,
  type $ZodType,
  $ZodUnion,
  safeParse,
} from "zod/v4/core";

import type { Partial } from "@/deep/partial";
import { narrow } from "@/narrow";
import type { record } from "@/record";

const merge = <T>(base: T, source: unknown): T => {
  if (!narrow.isObject(base) || !narrow.isObject(source)) return base;
  const fields: record.Unknown = {};
  for (const key in source) {
    const value = source[key];
    fields[key] = narrow.isPlainObject(value)
      ? merge(key in base ? base[key] : {}, value)
      : value;
  }
  return { ...base, ...fields };
};

/**
 * Writes the fields of each override over the base, in order. Nested plain objects
 * merge field by field, and one over a value that is not an object is dropped. Other
 * values, such as a Date, replace the base value whole.
 *
 * @returns the merged value. The base and its nested objects stay unchanged.
 */
export const override = <T>(base: T, ...overrides: Array<Partial<T>>): T =>
  overrides.reduce<T>(merge, base);

/** Resolves a wrapper whose fields merge as the fields of its inner schema do. */
const unwrap = (schema: $ZodType): $ZodType => {
  if (
    schema instanceof $ZodOptional ||
    schema instanceof $ZodNullable ||
    schema instanceof $ZodDefault ||
    schema instanceof $ZodPrefault ||
    schema instanceof $ZodReadonly
  )
    return unwrap(schema._zod.def.innerType);
  if (schema instanceof $ZodPipe) {
    // The pipe of zod.nullToUndefined keeps the shape of its input. Other transforms
    // can change it.
    const { in: input, out } = schema._zod.def;
    if (
      out instanceof $ZodTransform &&
      out._zod.def.transform === narrow.nullToUndefined
    )
      return unwrap(input);
  }
  return schema;
};

const mergeValidFields = <T>(base: T, override: unknown, wrapped: $ZodType): T => {
  const schema = unwrap(wrapped);
  if (schema instanceof $ZodUnion) {
    let merged = base;
    for (const option of schema._zod.def.options)
      merged = mergeValidFields(merged, override, option);
    return merged;
  }
  if (schema instanceof $ZodIntersection) {
    const { left, right } = schema._zod.def;
    return mergeValidFields(mergeValidFields(base, override, left), override, right);
  }
  if (
    !(schema instanceof $ZodObject) ||
    !narrow.isObject(base) ||
    !narrow.isObject(override)
  )
    return base;
  const { shape } = schema._zod.def;
  const fields: record.Unknown = {};
  for (const key in override) {
    const field = shape[key];
    if (field == null) continue;
    const value = override[key];
    const result = safeParse(field, value);
    if (result.success) fields[key] = result.data;
    if (!narrow.isPlainObject(value)) continue;
    const current = result.success ? result.data : base[key];
    if (narrow.isObject(current)) fields[key] = mergeValidFields(current, value, field);
    else if (current == null && !result.success) {
      const built = mergeValidFields({}, value, field);
      if (Object.keys(built).length > 0) fields[key] = built;
    }
  }
  return { ...base, ...fields };
};

/**
 * Writes each field of the override that the schema accepts over the base. Nested plain
 * objects merge field by field.
 *
 * @returns the merged value. The base and its nested objects stay unchanged.
 */
export const overrideValidItems = <A>(
  base: A,
  override: unknown,
  schema: z.ZodType<A>,
): A => mergeValidFields(base, override, schema);
