// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scale } from "@synnaxlabs/client";
import { deep, verbs } from "@synnaxlabs/x";
import type { z } from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "scale";
const PLURAL_RESOURCE_NAME = "scales";

export type RetrieveQuery = scale.RetrieveSingleParams;

export const { use: useRetrieve, useResult } = Flux.createRetrieve<
  RetrieveQuery,
  scale.Scale
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.scales.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.scales.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.scales.watch(query).getCached(),
});

const { useEnsure } = Flux.createRetrieve<RetrieveQuery, scale.Scale>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.scales.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.scales.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.scales.watch(query).getCached(),
});

export type ListQuery = scale.RetrieveMultipleParams;

/** Every scale that the query matches, kept live. */
export const { useResult: useResultList } = Flux.createRetrieve<
  ListQuery,
  scale.Scale[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.scales.watch(query)),
});

/** Creates a scale. The Core numbers a name that another scale has. */
export const { useUpdate: useCreate } = Flux.createUpdate<scale.New, scale.Scale>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data }) =>
    await client.scales.create(data, { renameIfTaken: true }),
});

export const formSchema = scale.scaleZ.pick({
  name: true,
  inputUnit: true,
  outputUnit: true,
  curve: true,
  serialNumber: true,
  calibrated: true,
  due: true,
});

export const formPath = deep.path<z.infer<typeof formSchema>>();

/** A form over the fields of a cached scale. */
export const useForm = Flux.createDocumentForm<
  scale.Key,
  scale.Scale,
  typeof formSchema
>({
  name: RESOURCE_NAME,
  schema: formSchema,
  domain: (client) => client.scales,
  useEnsure,
  toValues: ({ key: _, uses: __, ...values }) => values,
});

export interface RenameParams extends Pick<scale.Scale, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    // A dispatch reaches the Core only for a cached scale.
    await client.scales.retrieve(key);
    await client.scales.dispatch(key, scale.set({ path: ["name"], value: name }));
    return data;
  },
});

export type DeleteParams = scale.Key | scale.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.scales.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
