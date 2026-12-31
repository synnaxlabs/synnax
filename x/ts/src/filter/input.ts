// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { boolZ, containsZ, orderedZ, setZ, stringZ } from "@/filter/types.gen";

// Value arms come first, so a value of the wrong type reports the type of the line.
/**
 * ShorthandZ reads a line written as a value of T, a list of values of T, or the
 * operator O. Declarations name it, so they do not write out its full type at each
 * field.
 */
export interface ShorthandZ<
  O extends z.ZodType,
  T extends z.ZodType,
> extends z.ZodUnion<
  readonly [
    z.ZodPipe<T, z.ZodTransform<{ eq: z.output<T> }, z.output<T>>>,
    z.ZodPipe<z.ZodArray<T>, z.ZodTransform<{ in: z.output<T>[] }, z.output<T>[]>>,
    O,
  ]
> {}

const shorthandZ = <O extends z.ZodType, T extends z.ZodType>(
  op: O,
  t: T,
): ShorthandZ<O, T> =>
  z.union([
    t.transform((value) => ({ eq: value })),
    t.array().transform((values) => ({ in: values })),
    op,
  ]);

/** SetInputZ is the schema that {@link setInputZ} returns. */
export interface SetInputZ<T extends z.ZodType> extends ShorthandZ<
  ReturnType<typeof setZ<T>>,
  T
> {}

/** Reads a set line written as a value, a list of values, or a set operator. */
export const setInputZ = <T extends z.ZodType>(t: T): SetInputZ<T> =>
  shorthandZ(setZ(t), t);

/** OrderedInputZ is the schema that {@link orderedInputZ} returns. */
export interface OrderedInputZ<T extends z.ZodType> extends ShorthandZ<
  ReturnType<typeof orderedZ<T>>,
  T
> {}

/**
 * Reads an ordered line written as a value, a list of values, or an ordered operator.
 */
export const orderedInputZ = <T extends z.ZodType>(t: T): OrderedInputZ<T> =>
  shorthandZ(orderedZ(t), t);

/** Reads a string line written as a value, a list of values, or a string operator. */
export const stringInputZ: ShorthandZ<typeof stringZ, z.ZodString> = shorthandZ(
  stringZ,
  z.string(),
);

/** Reads a bool line written as a value or a bool operator. */
export const boolInputZ = z.union([
  z.boolean().transform((value) => ({ eq: value })),
  boolZ,
]);

const createContainsInputZ = <T extends z.ZodType>(t: T) =>
  z.union([
    t.transform((value) => ({ any: [value] })),
    t.array().transform((values) => ({ any: values })),
    containsZ(t),
  ]);

/** ContainsInputZ is the schema that {@link containsInputZ} returns. */
export interface ContainsInputZ<T extends z.ZodType> extends ReturnType<
  typeof createContainsInputZ<T>
> {}

/**
 * Reads a line on a list field written as a value, a list of values, or a contains
 * operator. A value or a list matches the records that hold any of them.
 */
export const containsInputZ: <T extends z.ZodType>(t: T) => ContainsInputZ<T> =
  createContainsInputZ;

const createListInputZ = <T extends z.ZodType>(t: T) =>
  z.union([t.array(), t.transform((value) => [value])]);

/** ListInputZ is the schema that {@link listInputZ} returns. */
export interface ListInputZ<T extends z.ZodType> extends ReturnType<
  typeof createListInputZ<T>
> {}

/** Reads a typed line that takes a list, written as a value or a list of values. */
export const listInputZ: <T extends z.ZodType>(t: T) => ListInputZ<T> =
  createListInputZ;

const holdsWhere = (value: unknown): boolean =>
  typeof value === "object" && value !== null && "where" in value;

/**
 * Reads a request written with a where tree, or with filter fields beside its options.
 * The presence of where picks the schema, so an error names the field at fault in the
 * form that the caller wrote.
 */
export const requestInputZ = <RequestOut, RequestIn, FieldsOut, FieldsIn>(
  request: z.ZodType<RequestOut, RequestIn>,
  fields: z.ZodType<FieldsOut, FieldsIn>,
) =>
  z.union([
    z.custom<FieldsIn>((value) => !holdsWhere(value), { abort: true }).pipe(fields),
    z.custom<RequestIn>(holdsWhere, { abort: true }).pipe(request),
  ]);

/** Input is the partial record that a shape of line schemas reads. */
export type Input<S extends Record<string, z.ZodType>> = {
  [K in keyof S]?: z.input<S[K]>;
};

/**
 * @returns input with the members named by fields moved into where. where is undefined
 * when input sets none of them, so the two requests hash alike.
 */
export const split = <T extends object, F extends keyof T>(
  input: T,
  fields: readonly F[],
  // Extract keeps the emitted declarations valid when T is generic: tsc cannot prove
  // that the field names it writes for F are keys of a deferred T.
): Omit<T, F> & { where?: Partial<Pick<T, Extract<F, keyof T>>> } => {
  const rest = { ...input };
  const where: Partial<Pick<T, F>> = {};
  for (const f of fields) {
    if (input[f] === undefined) continue;
    where[f] = input[f];
    delete rest[f];
  }
  return { ...rest, where: Object.keys(where).length > 0 ? where : undefined };
};

const createFieldsInputZ = <S extends z.core.$ZodShape, F extends string>(
  shape: S,
  fields: readonly (F & keyof z.core.$InferObjectOutput<S, {}>)[],
) => z.strictObject<S>(shape).transform((input) => split(input, fields));

/** FieldsInputZ is the schema that {@link fieldsInputZ} returns. */
export interface FieldsInputZ<
  S extends z.core.$ZodShape,
  F extends string,
> extends ReturnType<typeof createFieldsInputZ<S, F>> {}

/**
 * @returns the schema that reads an object of the given shape into a request whose
 * where holds the members named by fields, as {@link split} moves them. It rejects
 * unknown keys.
 */
export const fieldsInputZ: <S extends z.core.$ZodShape, F extends string>(
  shape: S,
  fields: readonly (F & keyof z.core.$InferObjectOutput<S, {}>)[],
) => FieldsInputZ<S, F> = createFieldsInputZ;
