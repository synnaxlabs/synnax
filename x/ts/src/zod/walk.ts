// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

type Schema = z.core.$ZodType;

/** Returns the options of a union to go into. */
type OptionsOf = (union: z.core.$ZodUnion) => readonly Schema[];

const allOptions: OptionsOf = (union) => union._zod.def.options;

/**
 * Returns schema and each schema it can check the same value with.
 * @param optionsOf - Picks the options of a union. Defaults to all of them.
 */
export const expand = (schema: Schema, optionsOf: OptionsOf = allOptions): Schema[] => {
  const { def } = (schema as z.core.$ZodTypes)._zod;
  const inner = (...schemas: readonly Schema[]): Schema[] => [
    schema,
    ...schemas.flatMap((s) => expand(s, optionsOf)),
  ];
  switch (def.type) {
    case "lazy":
      return inner(def.getter());
    case "pipe":
      return inner(def.in, def.out);
    case "union":
      return inner(...optionsOf(schema as z.core.$ZodUnion));
    case "intersection":
      return inner(def.left, def.right);
    default:
      return "innerType" in def ? inner(def.innerType) : [schema];
  }
};

const CONTAINERS = new Set<string>(["object", "record", "array", "tuple"]);

/** Returns whether the schema checks the values inside a value on their own. */
export const isContainer = (schema: Schema): boolean =>
  CONTAINERS.has(schema._zod.def.type);

/** Returns the schema that a container schema checks the value at key with. */
export const childOf = (schema: Schema, key: string): Schema | null | undefined => {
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
