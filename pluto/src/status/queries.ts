// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Declarations of the exports below name the resource schema types of the client.
import {
  query,
  type resource as _resource,
  status,
  TimeStamp,
} from "@synnaxlabs/client";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import { useEffect } from "react";
import * as z from "zod";

import { Flux } from "@/flux";
import { Synnax } from "@/synnax";

const RESOURCE_NAME = "status";
const PLURAL_RESOURCE_NAME = "statuses";

export const { useUpdate: useDelete } = Flux.createUpdate<status.Key | status.Key[]>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.statuses.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export type RetrieveQuery = status.SingleRetrieveParams;

/**
 * Returns a parse of the details of cached statuses, which the cache holds as the Core
 * sent them. A record gives the same object each time, so a reader renders again only
 * when the record changes.
 */
const createDetailsParser = <DetailsSchema extends z.ZodType>(
  detailsSchema?: DetailsSchema,
) => {
  type Typed = status.Status<DetailsSchema>;
  const parsed = new WeakMap<status.Status, Typed>();
  return (cached?: query.Cached<status.Status>): query.Cached<Typed> | undefined => {
    if (detailsSchema == null || !query.isLive(cached))
      return cached as query.Cached<Typed> | undefined;
    const held = parsed.get(cached);
    if (held != null) return held;
    const { details } = cached as status.Status<z.ZodUnknown>;
    const { success, data } = detailsSchema.safeParse(details);
    // With nothing cached, a reader fetches, and the fetch gives the error.
    if (!success) return undefined;
    const typed = { ...cached, details: data } as Typed;
    parsed.set(cached, typed);
    return typed;
  };
};

export const createRetrieve = <DetailsSchema extends z.ZodType = z.ZodNever>(
  detailsSchema?: DetailsSchema,
) => {
  const parse = createDetailsParser(detailsSchema);
  return Flux.createRetrieve<RetrieveQuery, status.Status<DetailsSchema>>({
    name: RESOURCE_NAME,
    retrieve: async ({ client, query }) =>
      await client.statuses.retrieve({ ...query, detailsSchema }),
    onChange: ({ client, query }, handler) =>
      client.statuses
        .watch(query)
        .onChange((result, error) => handler(parse(result), error)),
    getCached: ({ client, query }) => parse(client.statuses.watch(query).getCached()),
  });
};

export type RetrieveMultipleQuery = {
  keys: status.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  status.Status[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) =>
    await client.statuses.retrieve({ key: keys }),
  onChange: ({ client, query: { keys } }, handler) =>
    client.statuses.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.statuses.watch(keys).getCached(),
});

export const { use, useResult } = createRetrieve();

export const useSetSynchronizer = (onSet: (status: status.Status) => void): void => {
  const client = Synnax.use();
  useEffect(() => client?.statuses.onSet(onSet), [client, onSet]);
};

export const useDeleteSynchronizer = (onDelete: (key: status.Key) => void): void => {
  const client = Synnax.use();
  useEffect(() => client?.statuses.onDelete(onDelete), [client, onDelete]);
};

export const formSchema = status
  .statusZ()
  .extend({ name: z.string().trim().min(1, "Name is required") });

export const formPath = deep.path<z.infer<typeof formSchema>>();

const INITIAL_VALUES: z.infer<typeof formSchema> = {
  key: "",
  variant: "success",
  message: "",
  time: TimeStamp.now(),
  name: "",
  description: "",
  labels: [],
};

export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  retrieve: async ({ client, query }) => await client.statuses.retrieve(query),
  update: async ({ client, value, set }) => {
    set(formPath.time, TimeStamp.now());
    const v = value();
    if (primitive.isZero(v.key)) v.key = uuid.create();
    // An update keeps the stored labels, so the same transaction replaces them.
    await client.batch.send([
      client.statuses.setRequest(v),
      client.statuses.setLabelsRequest(v.key, v.labels),
    ]);
    set(formPath.key, v.key);
  },
  mountListeners: ({ client, query: { key }, reset, abandon }) =>
    client.statuses.watch(key).onChange((result) => {
      if (query.Deleted.matches(result)) abandon();
      else if (query.isLive(result)) reset(result);
    }),
});

export interface RenameParams extends Pick<status.Status, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data, onOptimisticComplete }) => {
    const { key, name } = data;
    await client.statuses.rename(key, name, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
