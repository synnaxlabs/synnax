// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/client";
import { type color as xcolor, deep, type record } from "@synnaxlabs/x";

import type { ColorRef } from "@/platform/multiedit/config";

/**
 * @returns a copy of the config with each path set to its value. An undefined value
 * removes the path, so the field reads as absent.
 */
const patch = <C>(config: C, entries: Array<[string, unknown]>): C => {
  const next = deep.copy(config);
  entries.forEach(([path, value]) => {
    if (value === undefined) deep.remove(next, path);
    else deep.set(next, path, value);
  });
  return next;
};

/**
 * @returns the value that every entry holds, compared deeply, or undefined when two
 * entries differ or there are none.
 */
export const common = <V>(values: V[]): V | undefined =>
  values.length > 0 && values.every((v) => deep.equal<unknown>(v, values[0]))
    ? values[0]
    : undefined;

/** A top-level field that any variant of the config union declares. */
export type Field<C> = C extends unknown ? keyof C & string : never;

/** The value a field holds on the variants that declare it. */
export type Value<C, F extends string> = C extends unknown
  ? F extends keyof C
    ? C[F]
    : never
  : never;

/** A field that holds a color reference on each variant that declares it. */
export type ColorKey<C> = {
  [F in Field<C>]: Value<C, F> extends color.Ref | undefined ? F : never;
}[Field<C>];

/** One element's stored color, and the color it paints while the value is absent. */
export interface ColorValue {
  value?: color.Ref;
  fallback: xcolor.Crude;
}

/** One element's config before and after an edit. */
export interface Update<C> {
  key: string;
  base: C;
  next: C;
}

export interface SelectionArgs<C extends { variant: string }> {
  /** The editable configs, by element key. */
  configs: Map<string, C>;
  /** The fields each variant declares, from fieldsByVariant. */
  fields: Map<string, Set<string>>;
  /** Called with every changed config. Never called empty. */
  onChange: (updates: Array<Update<C>>) => void;
}

/** Reads and writes one field across every selected element that declares it. */
export interface Selection<C> {
  /** @returns true if any selected element declares the field. */
  has: (field: Field<C>) => boolean;
  /** @returns true if there are selected elements and each one declares the field. */
  every: (field: Field<C>) => boolean;
  /** @returns the value of the field on the first element that declares it. */
  first: <F extends Field<C>>(field: F) => Value<C, F> | undefined;
  /** @returns the value of the field on each element that declares it. */
  values: <F extends Field<C>>(field: F) => Array<Value<C, F> | undefined>;
  /** @returns the stored color of each element that declares the field. */
  colors: (
    field: ColorKey<C>,
    fallback: (config: C, key: string) => xcolor.Crude,
  ) => ColorValue[];
  /** Sets the field on every element that declares it. Undefined removes it. */
  set: <F extends Field<C>>(field: F, value: Value<C, F> | undefined) => void;
  /** Sets the field on every element that declares it to fn of its current value. */
  update: <F extends Field<C>>(
    field: F,
    fn: (value: Value<C, F> | undefined) => Value<C, F> | undefined,
  ) => void;
  /** Sets the color field on every element that declares it. Undefined removes it. */
  setColor: (field: ColorKey<C>, value?: color.Ref) => void;
  /**
   * Sets every referenced color to the value.
   * @throws if a reference names an element outside the selection.
   */
  setColors: (refs: ColorRef[], value: color.Ref) => void;
}

/**
 * @returns a Selection over the configs.
 * @throws if a config's variant is missing from fields.
 */
export const selection = <C extends { variant: string }>({
  configs,
  fields,
  onChange,
}: SelectionArgs<C>): Selection<C> => {
  const declares = (config: C, field: string): boolean => {
    const declared = fields.get(config.variant);
    if (declared == null)
      throw new Error(`[multiedit] - no schema for ${config.variant}`);
    return declared.has(field);
  };
  const withField = (field: string): Array<[string, C]> =>
    Array.from(configs).filter(([, config]) => declares(config, field));
  const read = <V>(config: C, field: string): V | undefined =>
    (config as record.Unknown)[field] as V | undefined;
  const apply = (updates: Array<Update<C>>): void => {
    if (updates.length > 0) onChange(updates);
  };
  const update: Selection<C>["update"] = (field, fn) =>
    apply(
      withField(field).map(([key, base]) => ({
        key,
        base,
        next: patch(base, [[field, fn(read(base, field))]]),
      })),
    );
  return {
    has: (field) => withField(field).length > 0,
    every: (field) => configs.size > 0 && withField(field).length === configs.size,
    first: (field) => {
      const [entry] = withField(field);
      return entry == null ? undefined : read(entry[1], field);
    },
    values: (field) => withField(field).map(([, config]) => read(config, field)),
    colors: (field, fallback) =>
      withField(field).map(([key, config]) => ({
        value: read<color.Ref>(config, field),
        fallback: fallback(config, key),
      })),
    set: (field, value) => update(field, () => value),
    update,
    setColor: (field, value) =>
      apply(
        withField(field).map(([key, base]) => ({
          key,
          base,
          next: patch(base, [[field, value]]),
        })),
      ),
    setColors: (refs, value) =>
      apply(
        Array.from(
          Map.groupBy(refs, (r) => r.key),
          ([key, group]) => {
            const base = configs.get(key);
            if (base == null) throw new Error(`[multiedit] - no config for ${key}`);
            const entries = group.map((r): [string, unknown] => [r.path, value]);
            return { key, base, next: patch(base, entries) };
          },
        ),
      ),
  };
};
