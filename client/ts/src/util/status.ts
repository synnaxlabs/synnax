// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { filter, type record } from "@synnaxlabs/x";
import { z } from "zod";

/** SingleStatusParams queries one resource by key, with or without its status. */
export type SingleStatusParams<K extends record.Key> = {
  key: K;
  includeStatus?: boolean;
};

/** includesStatusZ accepts the queries that ask for the status. */
export const includesStatusZ = z.object({ includeStatus: z.literal(true) });

/** SERVER_FIELDS are the request fields that only the Core can resolve. */
export const SERVER_FIELDS = ["searchTerm", "limit", "after"] as const;

/** Drops includeStatus when unset so equivalent queries hash identically. */
const normalizeSingle = <K extends record.Key>({
  key,
  includeStatus,
}: SingleStatusParams<K>): SingleStatusParams<K> =>
  includeStatus === true ? { key, includeStatus: true } : { key };

export interface StatusRetrieveSchemasConfig<
  K extends z.ZodType<record.Key, record.Key>,
  RequestOut,
  RequestIn,
  FilterOut,
  FilterIn,
> {
  /** key is the schema of the resource key. */
  key: K;
  /** request is the schema of a retrieve request with a where. */
  request: z.ZodType<RequestOut, RequestIn>;
  /** filter is the schema of the filter fields that a request may hold at its top. */
  filter: z.ZodType<FilterOut, FilterIn>;
}

/**
 * @returns the schemas that read the retrieve params of a resource that owns a status:
 * - requestParamsZ reads a request, or filter fields at its top into a request.
 * - retrieveParamsZ reads a single query or a request into what the Core takes.
 * - singleQueryZ reads a single query or a bare key into a normalized single query.
 */
export const createStatusRetrieveSchemas = <
  K extends z.ZodType<record.Key, record.Key>,
  RequestOut,
  RequestIn,
  FilterOut,
  FilterIn,
>(
  cfg: StatusRetrieveSchemasConfig<K, RequestOut, RequestIn, FilterOut, FilterIn>,
) => {
  const requestParamsZ = filter.requestInputZ(cfg.request, cfg.filter);
  // Zod cannot resolve the output of a shape whose key schema is generic.
  const singleZ = z.strictObject({
    key: cfg.key,
    includeStatus: z.boolean().optional(),
  }) as unknown as z.ZodType<
    SingleStatusParams<z.output<K>>,
    SingleStatusParams<z.input<K>>
  >;
  const singleRetrieveParamsZ = singleZ.transform(({ key, includeStatus }) => ({
    where: { key: { eq: key } },
    includeStatus,
  }));
  return {
    requestParamsZ,
    retrieveParamsZ: z.union([singleRetrieveParamsZ, requestParamsZ]),
    singleQueryZ: z
      .union([singleZ, cfg.key.transform((key) => ({ key }))])
      .transform((q) => normalizeSingle<z.output<K>>(q)),
  };
};
