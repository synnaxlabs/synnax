// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";
import { getDiscriminatedOption, safeParse } from "zod/v4/core";

import { narrow } from "@/narrow";
import { childOf, expand, isContainer } from "@/zod/walk";

type Schema = z.core.$ZodType;

/**
 * Maps a value that a schema checks. Returns the value itself to leave it, or undefined
 * to take it out.
 */
export type ValueMapper = (schema: Schema, value: unknown) => unknown;

/** Returns the option of the union that reads the value, or none. */
const optionOf = (union: z.core.$ZodUnion, value: unknown): Schema[] => {
  const { def } = union._zod;
  const discriminator = (def as Partial<z.core.$ZodDiscriminatedUnionDef>)
    .discriminator;
  const option =
    discriminator == null
      ? def.options.find((o) => safeParse(o, value).success)
      : getDiscriminatedOption(
          union as z.core.$ZodDiscriminatedUnion,
          (narrow.isObject(value) ? value[discriminator] : undefined) as never,
        );
  return option == null ? [] : [option];
};

/** Returns whether the schema refuses an object without the key. */
const requires = (schema: Schema, key: string): boolean => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  if (def.type !== "object" || !Object.hasOwn(def.shape, key)) return false;
  const field = def.shape[key];
  return field != null && !safeParse(field, undefined).success;
};

const mapAll = (candidates: Schema[], value: unknown, map: ValueMapper): unknown => {
  if (value == null) return value;
  const schemas = candidates.flatMap((s) => expand(s, (u) => optionOf(u, value)));
  for (const schema of schemas) {
    const next = map(schema, value);
    if (next !== value) return next;
  }
  const containers = schemas.filter(isContainer);
  if (typeof value !== "object" || containers.length === 0) return value;
  const mapChild = (key: string, child: unknown): unknown => {
    const known = containers.map((s) => childOf(s, key)).filter((s) => s != null);
    return mapAll(known, child, map);
  };
  if (Array.isArray(value)) {
    const next = value.map((child: unknown, i) => mapChild(String(i), child));
    if (next.every((child, i) => child === value[i])) return value;
    return next.filter((child, i) => child !== undefined || value[i] === undefined);
  }
  let copy: Record<string, unknown> | undefined;
  for (const [key, child] of Object.entries(value)) {
    const next = mapChild(key, child);
    if (next === child) continue;
    copy ??= { ...value };
    if (next !== undefined) copy[key] = next;
    else if (containers.some((s) => requires(s, key))) return undefined;
    else delete copy[key];
  }
  return copy ?? value;
};

/**
 * Maps the values in a document that the schema reads, from the outside in. In a union,
 * it goes into the option that reads the value. It does not go into a value that it
 * replaced, or into a field that the schema does not know.
 *
 * A value that is taken out leaves its field absent, or its list one entry shorter. An
 * object goes with it when the schema requires the field.
 *
 * @returns value itself when map leaves every value, and a copy otherwise. Undefined
 * when value itself is taken out.
 *
 * @example
 * const labelZ = z.string();
 * const itemZ = z.object({ label: labelZ.optional(), width: z.number() });
 * mapValues(itemZ, { label: "a", width: 2 }, (schema, value) =>
 *   schema === labelZ ? undefined : value,
 * ); // { width: 2 }
 */
export const mapValues = <T>(
  schema: z.ZodType,
  value: T,
  map: ValueMapper,
): T | undefined => mapAll([schema], value, map) as T | undefined;
