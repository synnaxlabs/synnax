// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { deep, verbs } from "@synnaxlabs/x";
import type { z } from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";
import { Project } from "@/project";

const RESOURCE_NAME = "ICD";
const PLURAL_RESOURCE_NAME = "ICDs";

const IMPORT_VERBS: verbs.Verbs = {
  present: "import",
  participle: "importing",
  past: "imported",
};

export type RetrieveQuery = icd.RetrieveSingleParams;

export const { use, useResult, useEnsure, useTombstone, createSelector } =
  Flux.createRetrieve<RetrieveQuery, icd.ICD>({
    name: RESOURCE_NAME,
    retrieve: async ({ client, query }) => await client.icds.retrieve(query),
    onChange: ({ client, query }, handler) =>
      client.icds.watch(query).onChange(handler),
    getCached: ({ client, query }) => client.icds.watch(query).getCached(),
    awaitCreation: true,
  });

export type RetrieveMultipleQuery = {
  keys: icd.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  icd.ICD[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => await client.icds.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.icds.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.icds.watch(keys).getCached(),
});

export const useName = createSelector(({ name }) => name);

export const useProject = createSelector(({ project }) => project);

export type ListQuery = icd.RetrieveMultipleParams;

/** Every ICD that the query matches, kept live. */
export const { useResult: useResultList } = Flux.createRetrieve<ListQuery, icd.ICD[]>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.icds.watch(query)),
});

/** Lists ICDs. In a document, it leaves out those of other projects. */
export const useList = ({
  query,
  ...rest
}: Omit<
  Flux.UseListParams<ListQuery, icd.ICD>,
  "itemQuery" | "name"
> = {}): Flux.UseListReturn<icd.Key, icd.ICD> => {
  const where = Project.useDocumentWhere(query?.where);
  return Flux.useList((client) => client.icds, {
    ...rest,
    query: query === null ? null : { ...query, ...(where != null && { where }) },
    name: PLURAL_RESOURCE_NAME,
  });
};

export interface CreateParams extends icd.New {}

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams, icd.ICD>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data, onOptimisticComplete }) =>
    await client.icds.create(data, {
      renameIfTaken: true,
      onOptimistic: async ([optimistic]) => await onOptimisticComplete(optimistic),
    }),
});

export interface RenameParams extends Pick<icd.ICD, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.icds.rename(key, name);
    return data;
  },
});

export type DeleteParams = icd.Key | icd.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.icds.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface ImportParams {
  key: icd.Key;
  format: icd.ImportFormat;
  data: Uint8Array;
}

export const { useUpdate: useImport } = Flux.createUpdate<ImportParams, icd.ICD>({
  name: RESOURCE_NAME,
  verbs: IMPORT_VERBS,
  update: async ({ client, data: { key, format, data } }) =>
    await client.icds.import(key, data, format),
});

export interface ImportNewParams extends Omit<ImportParams, "key"> {
  name: string;
}

/** Creates an ICD named name from imported data. A failed import creates no ICD. */
export const { useUpdate: useImportNew } = Flux.createUpdate<ImportNewParams, icd.ICD>({
  name: RESOURCE_NAME,
  verbs: IMPORT_VERBS,
  update: async ({ client, data: { name, format, data } }) =>
    await client.icds.import({ name }, data, format, { renameIfTaken: true }),
});

export const formSchema = icd.icdZ.pick({ name: true, messages: true, framing: true });

export const formPath = deep.path<z.infer<typeof formSchema>>();

/**
 * A form over the name, messages, and framing of a cached ICD. Each edit reaches the
 * Core as a path action. Problems do not stop an edit: {@link useCheck} shows them.
 */
export const useForm = Flux.createDocumentForm<icd.Key, icd.ICD, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  domain: (client) => client.icds,
  useEnsure,
  toValues: ({ name, messages, framing }) => ({ name, messages, framing }),
});
