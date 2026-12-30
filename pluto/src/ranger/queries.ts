// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type color,
  label,
  query as clientQuery,
  ranger,
  type Synnax as SynnaxClient,
} from "@synnaxlabs/client";
import {
  type CrudeTimeRange,
  deep,
  destructor,
  primitive,
  stringTimeRangeZ,
  strings,
  TimeRange,
  unique,
  verbs,
} from "@synnaxlabs/x";
import { useEffect } from "react";
import * as z from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Label } from "@/label";
import { Synnax } from "@/synnax";

const RESOURCE_NAME = "range";
const PLURAL_RESOURCE_NAME = "ranges";
const METADATA_RESOURCE_NAME = "metadata";
const PLURAL_METADATA_RESOURCE_NAME = "metadata";
const PARENT_RESOURCE_NAME = "parent range";
const PLURAL_PARENT_RESOURCE_NAME = "parent ranges";

export type RetrieveQuery = {
  key: ranger.Key;
};

export const useSetSynchronizer = (onSet: (range: ranger.Payload) => void): void => {
  const client = Synnax.use();
  useEffect(() => client?.ranges.onSet((range) => onSet(range.payload)), [client]);
};

export const useDeleteSynchronizer = (onDelete: (key: ranger.Key) => void): void => {
  const client = Synnax.use();
  useEffect(() => client?.ranges.onDelete((key) => onDelete(key)), [client]);
};

export const { useResult: useResultParent } = Flux.createRetrieve<
  RetrieveQuery,
  ranger.Range | null
>({
  name: PARENT_RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) =>
    await client.ranges.parent.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.ranges.parent.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) =>
    client.ranges.parent.watch(key).getCached(),
});

export type AncestorsQuery = {
  keys: ranger.Key[];
};

type Links = Record<ranger.Key, ranger.Key | null>;

/** Adds the parent of each range to links, and returns the keys above that it lacks. */
const link = (links: Links, ranges: ranger.Range[]): ranger.Key[] => {
  ranges.forEach(({ key, parent }) => (links[key] = parent ?? null));
  return unique.unique(
    ranges.flatMap(({ parent }) => (parent == null || parent in links ? [] : [parent])),
  );
};

const getCachedAncestors = (
  client: SynnaxClient,
  keys: ranger.Key[],
): Links | undefined => {
  const links: Links = {};
  let level = keys;
  while (level.length > 0) {
    const ranges = client.ranges.watch(level).getCached();
    if (!clientQuery.isLive(ranges)) return undefined;
    level = link(links, ranges);
  }
  return links;
};

/**
 * The parent of each of the ranges and of each range above them: a key maps to the key
 * of its parent, or to null at the top. A move of one of them updates the answer.
 */
export const { useResult: useResultAncestors } = Flux.createRetrieve<
  AncestorsQuery,
  Links
>({
  name: PLURAL_PARENT_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => {
    const links: Links = {};
    let level = keys;
    while (level.length > 0) level = link(links, await client.ranges.retrieve(level));
    return links;
  },
  onChange: ({ client, query: { keys } }, handler) => {
    const notify = () => handler(getCachedAncestors(client, keys));
    const offSet = client.ranges.onSet(notify);
    const offDelete = client.ranges.onDelete(notify);
    return () => destructor.unwind(offSet, offDelete);
  },
  getCached: ({ client, query: { keys } }) => getCachedAncestors(client, keys),
  // Each read builds new links, so equal links keep the answer.
  equal: deep.equal,
});

export const { use, useEnsure, useTombstone, createSelector, useResult } =
  Flux.createRetrieve<RetrieveQuery, ranger.Range>({
    name: RESOURCE_NAME,
    retrieve: async ({ client, query: { key } }) => await client.ranges.retrieve(key),
    onChange: ({ client, query: { key } }, handler) =>
      client.ranges.watch(key).onChange(handler),
    getCached: ({ client, query: { key } }) => client.ranges.watch(key).getCached(),
  });

/**
 * @returns the text to show in place of a range that the Core deleted or that does not
 * load, as when the user cannot read it.
 */
export const missingText = (result: Flux.Result<ranger.Range>): string | undefined => {
  if (Flux.isDeleted(result)) return "Deleted range";
  return result.variant === "error" ? "Unavailable range" : undefined;
};

export type RetrieveMultipleQuery = {
  keys: ranger.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  ranger.Range[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) =>
    await client.ranges.retrieve({ key: keys }),
  onChange: ({ client, query: { keys } }, handler) =>
    client.ranges.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.ranges.watch(keys).getCached(),
});

/** The ranges that match the params. A change to a range updates the answer. */
export const { useResult: useResultList } = Flux.createRetrieve<
  ranger.RetrieveMultipleParams,
  ranger.Range[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.ranges.watch(query)),
});

const timeRangeZ = stringTimeRangeZ.refine(
  ({ start, end }) => BigInt(end) >= BigInt(start),
  { error: "End time must be after start time" },
);

export const createFormSchema = z.object({
  ...ranger.newZ.omit({ timeRange: true }).shape,
  name: z.string().trim().min(1, "Name is required"),
  labels: z.array(label.keyZ),
  parent: z.string().optional(),
  timeRange: timeRangeZ,
});

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  labels: [],
  parent: "",
  timeRange: { start: "0", end: "0" },
};

/** A form that creates a range when the caller saves it. */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  schema: createFormSchema,
  initialValues: ZERO_CREATE_FORM_VALUES,
  update: async ({ client, value: getValue, reset }) => {
    const value = getValue();
    const rng = await client.ranges.create({
      ...value,
      name: value.name.trim(),
      parent: primitive.isNonZero(value.parent) ? value.parent : undefined,
    });
    reset({
      ...value,
      ...rng.payload,
      timeRange: rng.timeRange.string,
      parent: value.parent,
    });
  },
});

export const formSchema = z.object({
  name: z.string().min(1, "Name is required"),
  timeRange: timeRangeZ,
});

export const formPath = deep.path<z.infer<typeof formSchema>>();

/** A form over the name and time range of a cached range. */
export const useForm = Flux.createDocumentForm<
  ranger.Key,
  ranger.Range,
  typeof formSchema
>({
  name: RESOURCE_NAME,
  schema: formSchema,
  domain: (client) => client.ranges,
  useEnsure,
  toValues: ({ name, timeRange }) => ({ name, timeRange: timeRange.string }),
});

export const useLabels = (key: ranger.Key | null): label.Label[] | undefined => {
  const labels = useResult(key == null ? null : { key }).data?.labels;
  return Label.useResultMultiple(labels == null ? null : { keys: labels }).data;
};

export type MetadataQuery = {
  rangeKey: ranger.Key;
};

export const { useResult: useResultMetadata } = Flux.createRetrieve<
  MetadataQuery,
  ranger.metadata.Pair[]
>({
  name: PLURAL_METADATA_RESOURCE_NAME,
  retrieve: async ({ client, query: { rangeKey } }) =>
    await client.ranges.metadata.retrieve(rangeKey),
  onChange: ({ client, query: { rangeKey } }, handler) =>
    client.ranges.metadata.watch(rangeKey).onChange(handler),
  getCached: ({ client, query: { rangeKey } }) =>
    client.ranges.metadata.watch(rangeKey).getCached(),
});

export const metadataFormSchema = ranger.metadata.pairZ.extend({
  key: z.string().trim().min(1, "Key is required"),
});

export const metadataFormPath = deep.path<z.infer<typeof metadataFormSchema>>();

const ZERO_METADATA_FORM_VALUES: z.infer<typeof metadataFormSchema> = {
  key: "",
  value: "",
  range: "",
};

/** A form that creates a metadata pair on a range when it saves. */
export const useCreateMetadataForm = Flux.createForm<null, typeof metadataFormSchema>({
  name: METADATA_RESOURCE_NAME,
  schema: metadataFormSchema,
  initialValues: ZERO_METADATA_FORM_VALUES,
  // The refusal of a taken key names the key itself, so it needs no field name.
  refusalText: (path, message) =>
    path === String(metadataFormPath.key) && message.endsWith(" already exists")
      ? strings.startSentence(message)
      : null,
  update: async ({ client, value: getPair }) => {
    // The form holds the text as typed, so the schema trims it.
    const { key, value, range } = metadataFormSchema.parse(getPair());
    await client.ranges.getMetadata(range).create(key, value);
  },
});

export interface DeleteMetadataParams extends MetadataQuery {
  key: string;
}

export const { useUpdate: useDeleteMetadata } = Flux.createUpdate<DeleteMetadataParams>(
  {
    name: METADATA_RESOURCE_NAME,
    verbs: verbs.DELETE,
    update: async ({ client, data, onOptimisticComplete }) => {
      const { key, rangeKey } = data;
      await client.ranges.getMetadata(rangeKey).delete(key, {
        onOptimistic: async () => await onOptimisticComplete(data),
      });
      return data;
    },
  },
);

export interface SetMetadataParams extends MetadataQuery, ranger.metadata.Pair {}

export const { useUpdate: useUpdateMetadata } = Flux.createUpdate<SetMetadataParams>({
  name: METADATA_RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data, onOptimisticComplete }) => {
    const { range, key, value } = data;
    await client.ranges.getMetadata(range).set(key, value, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export const { useUpdate: useCreate } = Flux.createUpdate<ranger.New, ranger.Payload>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data }) => (await client.ranges.create(data)).payload,
});

export type DeleteParams = ranger.Key | ranger.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.ranges.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface RenameParams extends Pick<ranger.Payload, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.ranges.rename(key, name);
    return data;
  },
});

export interface SetTimeRangeParams {
  key: ranger.Key;
  timeRange: CrudeTimeRange;
}

export const { useUpdate: useSetTimeRange } = Flux.createUpdate<SetTimeRangeParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { start, end } = new TimeRange(data.timeRange);
    // Bigints keep each stamp exact. A number rounds it by up to 128 ns.
    const value = { start: start.valueOf(), end: end.valueOf() };
    await client.ranges.dispatch(data.key, ranger.set({ path: ["timeRange"], value }));
    return data;
  },
});

export interface SetColorParams {
  key: ranger.Key;
  /** The color of the range. Undefined clears it. */
  color?: color.Ref;
}

export const { useUpdate: useSetColor } = Flux.createUpdate<SetColorParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, color: value } = data;
    await client.ranges.dispatch(
      key,
      ranger.set({ path: ["color"], value: value ?? null }),
    );
    return data;
  },
});

export interface SetParentParams {
  key: ranger.Key;
  /** The key of the new parent. Null makes the range a top-level range. */
  parent: ranger.Key | null;
}

export const { useUpdate: useSetParent } = Flux.createUpdate<SetParentParams>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, parent } = data;
    await client.ranges.dispatch(key, ranger.set({ path: ["parent"], value: parent }));
    return data;
  },
});

export interface KeyParams {
  key: ranger.Key;
}

export const useName = createSelector(({ name }) => name);
