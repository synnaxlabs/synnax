// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";
import {
  $ZodAny,
  $ZodArray,
  $ZodCatch,
  $ZodCodec,
  $ZodDefault,
  $ZodDiscriminatedUnion,
  $ZodLazy,
  $ZodMap,
  $ZodNonOptional,
  $ZodNullable,
  $ZodObject,
  $ZodOptional,
  $ZodPipe,
  $ZodPrefault,
  $ZodReadonly,
  $ZodRecord,
  $ZodTransform,
  $ZodTuple,
  type $ZodType,
  $ZodUnion,
  $ZodUnknown,
  getDiscriminatedOption,
} from "zod/v4/core";

import { deep } from "@/deep";
import { narrow } from "@/narrow";
import { record } from "@/record";

/** Options for {@link getFieldSchema}. */
export interface GetFieldSchemaOptions<
  O extends boolean | undefined = boolean | undefined,
> {
  /** Whether a path the schema does not contain returns null instead of throwing. */
  optional?: O;
  /**
   * The document the path is read against. Needed to resolve a path through a
   * discriminated union.
   */
  values?: unknown;
}

const NOT_FOUND = Symbol("notFound");
type NotFound = typeof NOT_FOUND;

/** Resolves an optional, default, nullable, pipe, or lazy wrapper to what it wraps. */
export const unwrap = (schema: $ZodType): $ZodType => {
  for (;;)
    if (
      schema instanceof $ZodOptional ||
      schema instanceof $ZodDefault ||
      schema instanceof $ZodPrefault ||
      schema instanceof $ZodNullable ||
      schema instanceof $ZodReadonly ||
      schema instanceof $ZodCatch ||
      schema instanceof $ZodNonOptional
    )
      schema = schema._zod.def.innerType;
    // A core codec has the def of a pipe but not its class.
    else if (schema instanceof $ZodPipe || schema instanceof $ZodCodec) {
      // A preprocess pipes a transform into the schema; a transform pipes out of it.
      const { in: input, out } = schema._zod.def;
      schema = input instanceof $ZodTransform ? out : input;
    } else if (schema instanceof $ZodLazy) schema = schema._zod.def.getter();
    else return schema;
};

/** A discriminated union that a path goes into. */
export interface Discriminator {
  /** The path to the discriminator field of the union. */
  path: string[];
  /** The discriminator value that the document holds. */
  value: unknown;
}

/** Reads one path part off a document. A list entry is found by key, then by index. */
const child = (values: unknown, part: string): unknown => {
  if (Array.isArray(values)) {
    const keyed = record.indexOfKey(values, part);
    const i = keyed >= 0 ? keyed : deep.getIndex(part);
    return i == null ? undefined : values[i];
  }
  return narrow.isObject(values) ? values[part] : undefined;
};

// Zod types the value by the outputs of the options, which are not known here, and leaves
// out that no option can match.
const findOption = (
  union: $ZodDiscriminatedUnion,
  value: unknown,
): $ZodType | undefined =>
  getDiscriminatedOption<ReadonlyArray<$ZodType<any>>, string, any>(union, value);

/**
 * Finds the schema at parts[index:] below schema, where values is the document at the
 * same place. Pushes each discriminated union that the path goes into onto found.
 */
const walk = (
  schema: $ZodType,
  parts: string[],
  index: number,
  values: unknown,
  found: Discriminator[],
): $ZodType | NotFound => {
  const part = parts[index];
  if (part == null) return schema;
  schema = unwrap(schema);
  if (schema instanceof $ZodUnknown || schema instanceof $ZodAny) return schema;
  if (schema instanceof $ZodObject) {
    const { shape, catchall } = schema._zod.def;
    const best = deep.step(shape, parts, index);
    const field = best == null ? null : shape[best.key];
    if (best != null && field != null) {
      const value = child(values, String(best.key));
      return walk(field, parts, best.end, value, found);
    }
    if (catchall == null) return NOT_FOUND;
    return walk(catchall, parts, index + 1, child(values, part), found);
  }
  if (schema instanceof $ZodArray) {
    const { element } = schema._zod.def;
    return walk(element, parts, index + 1, child(values, part), found);
  }
  if (schema instanceof $ZodTuple) {
    const i = deep.getIndex(part);
    if (i == null) return NOT_FOUND;
    const { items, rest } = schema._zod.def;
    const item = items[i] ?? rest;
    if (item == null) return NOT_FOUND;
    const value = Array.isArray(values) ? values[i] : undefined;
    return walk(item, parts, index + 1, value, found);
  }
  if (schema instanceof $ZodRecord || schema instanceof $ZodMap) {
    const { valueType } = schema._zod.def;
    return walk(valueType, parts, index + 1, child(values, part), found);
  }
  if (schema instanceof $ZodDiscriminatedUnion) {
    const { discriminator } = schema._zod.def;
    const value = narrow.isObject(values) ? values[discriminator] : undefined;
    const option = findOption(schema, value);
    if (option == null) return NOT_FOUND;
    found.push({ path: [...parts.slice(0, index), discriminator], value });
    return walk(option, parts, index, values, found);
  }
  if (schema instanceof $ZodUnion) {
    // A plain union is a migration or a loose alternative: the first member that
    // contains the path serves it.
    const length = found.length;
    for (const option of schema._zod.def.options) {
      const res = walk(option, parts, index, values, found);
      if (res !== NOT_FOUND) return res;
      found.length = length;
    }
  }
  return NOT_FOUND;
};

/**
 * Finds the schema of the field at a dot-separated path, or at a list of segments when
 * a segment can hold a dot.
 *
 * A segment may name an object key, the key or index of an array element, a tuple
 * index, or a record key. Wrappers such as optional, default, and pipe are transparent.
 * Inside a discriminated union the member is chosen by the discriminator `values` holds
 * there; inside a plain union, by the first member that contains the path. A
 * `z.unknown()` or `z.any()` accepts any remaining path.
 *
 * @throws {Error} if the schema does not contain the path and `optional` is not set. A
 * discriminated union with no discriminator in `values` contains no path.
 */
export function getFieldSchema(
  schema: z.ZodType,
  path: string | string[],
  options?: GetFieldSchemaOptions<false>,
): z.ZodType;
export function getFieldSchema(
  schema: z.ZodType,
  path: string | string[],
  options?: GetFieldSchemaOptions,
): z.ZodType | null;
export function getFieldSchema(
  schema: z.ZodType,
  path: string | string[],
  { optional = false, values }: GetFieldSchemaOptions = {},
): z.ZodType | null {
  const parts = Array.isArray(path)
    ? path
    : path === ""
      ? []
      : path.split(deep.SEPARATOR);
  const res = walk(schema, parts, 0, values, []);
  if (res instanceof z.ZodType) return res;
  if (optional) return null;
  throw new Error(`Schema does not contain the path ${parts.join(deep.SEPARATOR)}`);
}

/**
 * Lists the discriminated unions that a path goes into, from the root down, with the
 * discriminator value that `values` holds for each. A union that the path ends at does
 * not count. A segment into an array names the `key` of an entry, or else its index. A
 * `z.unknown()` or `z.any()` holds no unions below it.
 *
 * @throws {Error} if the schema does not contain the path, or `values` holds no
 * discriminator for a union that the path goes into.
 */
export const getDiscriminators = (
  schema: z.ZodType,
  path: string[],
  values: unknown,
): Discriminator[] => {
  const found: Discriminator[] = [];
  if (walk(schema, path, 0, values, found) !== NOT_FOUND) return found;
  throw new Error(`Schema does not contain the path ${path.join(deep.SEPARATOR)}`);
};
