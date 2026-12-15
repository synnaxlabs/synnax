// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { filter, zod } from "@synnaxlabs/x";
import type { z } from "zod";

import { MultipleFoundError, NotFoundError, ValidationError } from "@/errors";

/**
 * Checks that a retrieve of one record found exactly one.
 * @param name - The name of the record type, such as "range".
 * @param request - The request that the retrieve sent. The errors describe its search
 * term and filter.
 * @param results - The records that the retrieve found.
 * @param isSingle - Whether the retrieve was for one record. If false, nothing is
 * checked.
 * @throws {NotFoundError} if results is empty.
 * @throws {MultipleFoundError} if results holds more than one record.
 */
export const checkForMultipleOrNoResults = <R>(
  name: string,
  { where, searchTerm }: { where?: object; searchTerm?: string },
  results: R[],
  isSingle: boolean,
): void => {
  if (!isSingle || results.length === 1) return;
  const description = where == null ? "" : filter.describe(where);
  let clause = description === "" ? "" : ` where ${description}`;
  if (searchTerm != null && searchTerm !== "")
    clause = ` matching ${JSON.stringify(searchTerm)}${clause}`;
  if (results.length === 0) throw new NotFoundError(`Found no ${name}${clause}`);
  throw new MultipleFoundError(
    `Expected one ${name}${clause}, but found ${results.length}`,
  );
};

/**
 * @returns the error for params that address one record by a plain key but fail the
 * single-query schema of the named record type.
 */
export const singleQueryError = (
  name: string,
  input: unknown,
  error: z.ZodError,
): ValidationError => {
  const cause = new zod.ParseError({
    issues: error.issues,
    input,
    label: `${name} single query params`,
    cause: error,
  });
  return new ValidationError(
    `${name} params address a single key but do not match the single-query ` +
      `schema.\n${cause.message}`,
    { cause },
  );
};

/**
 * @returns the schema of {@link filter.requestInputZ} for request, with the filter
 * fields that fields builds from the members of request but where.
 */
export const requestInputZ = <
  Shape extends z.ZodRawShape & { where: z.ZodType },
  FieldsOut,
  FieldsIn,
>(
  request: z.ZodObject<Shape>,
  fields: (options: Omit<Shape, "where">) => z.ZodType<FieldsOut, FieldsIn>,
) => {
  const { where: _, ...options } = request.shape;
  return filter.requestInputZ(request, fields(options));
};
