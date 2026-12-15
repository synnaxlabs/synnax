// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { record, state } from "@synnaxlabs/x";
import * as z from "zod";

import type { query } from "@/query";
import type { status } from "@/status";
import { checkForMultipleOrNoResults, requestInputZ } from "@/util/retrieve";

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
  Shape extends z.ZodRawShape & { where: z.ZodType },
  FilterOut,
  FilterIn,
> {
  /** key is the schema of the resource key. */
  key: K;
  /** request is the schema of a retrieve request with a where. */
  request: z.ZodObject<Shape>;
  /**
   * filter builds the schema of the filter fields that a request may hold at its top
   * from the members of request but where.
   */
  filter: (options: Omit<Shape, "where">) => z.ZodType<FilterOut, FilterIn>;
}

/**
 * @returns the schemas that read the retrieve params of a resource that owns a status:
 * - requestParamsZ reads a request, or filter fields at its top into a request.
 * - retrieveParamsZ reads a single query or a request into what the Core takes.
 * - singleQueryZ reads a single query or a bare key into a normalized single query.
 */
export const createStatusRetrieveSchemas = <
  K extends z.ZodType<record.Key, record.Key>,
  Shape extends z.ZodRawShape & { where: z.ZodType },
  FilterOut,
  FilterIn,
>(
  cfg: StatusRetrieveSchemasConfig<K, Shape, FilterOut, FilterIn>,
) => {
  const requestParamsZ = requestInputZ(cfg.request, cfg.filter);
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

export interface FetchWithStatusesConfig<
  K extends record.Key,
  Stored extends state.State & record.Keyed<K>,
  Fetched,
> {
  /** store caches the resources without their statuses. */
  store: query.Table<K, Stored>;
  /** statuses caches the statuses. */
  statuses: query.Table<status.Key, status.Status>;
  /** strip drops the status of a fetched resource. */
  strip: (fetched: Fetched) => Stored;
}

/**
 * Runs fetch, then ingests the fetched resources into the store, with the seq of the
 * Core read, and their statuses into the status table. A change that streams in during
 * the fetch is newer than its reply.
 * @returns the fetched resources.
 */
export const fetchWithStatuses = async <
  K extends record.Key,
  Stored extends state.State & record.Keyed<K>,
  Fetched extends { status?: status.Status | null },
>(
  { store, statuses, strip }: FetchWithStatusesConfig<K, Stored, Fetched>,
  fetch: () => Promise<query.Answer<Fetched>>,
): Promise<Fetched[]> =>
  await store.track(
    async (since) =>
      await statuses.track(async (statusSince) => {
        const { records, seq } = await fetch();
        store.ingest(records.map(strip), { since, seq });
        records.forEach(({ status: st }) => {
          if (st != null) statuses.ingest(st, { since: statusSince });
        });
        return records;
      }),
  );

/**
 * Retrieves the resource of a single query through the store. A query that includes the
 * status refreshes the resource, since its cached status may not have synced.
 * @param name - The name of the resource type, such as "NI chassis".
 * @throws {NotFoundError} if the resource does not exist.
 */
export const retrieveSingleWithStatus = async <
  K extends record.Key,
  Stored extends state.State & record.Keyed<K>,
>(
  store: query.Table<K, Stored>,
  name: string,
  { key, includeStatus }: SingleStatusParams<K>,
): Promise<Stored> => {
  const found = await store.retrieve([key], { refresh: includeStatus === true });
  checkForMultipleOrNoResults(name, { where: { key: { eq: key } } }, found, true);
  return found[0];
};
