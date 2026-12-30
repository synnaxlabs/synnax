// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { rack, secret } from "@synnaxlabs/client";
import { deep, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "secret";
const PLURAL_RESOURCE_NAME = "secrets";

// Distributes over the union so each variant keeps its own fields.
export type ListQuery = secret.RetrieveMultipleParams extends infer P
  ? P extends unknown
    ? Omit<P, "includeUses">
    : never
  : never;

/** Lists secrets by name, unless the query sets an order. */
export const useList = ({
  query,
  ...rest
}: Omit<Flux.UseListParams<ListQuery, secret.Secret>, "name"> = {}): Flux.UseListReturn<
  secret.Key,
  secret.Secret
> =>
  Flux.useList((client) => client.secrets, {
    ...rest,
    name: PLURAL_RESOURCE_NAME,
    query: query === null ? null : { order: { field: "name" }, ...query },
  });

export type RetrieveQuery = secret.RetrieveSingleParams;

export const { use, useResult } = Flux.createRetrieve<RetrieveQuery, secret.Secret>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.secrets.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.secrets.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.secrets.watch(query).getCached(),
});

export type RetrieveMultipleQuery = secret.RetrieveMultipleParams;

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  secret.Secret[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.secrets.watch(query)),
});

// The form holds the fields of both sources, so a switch keeps what was entered.
const createFieldsZ = z.object({
  key: secret.keyZ.optional(),
  name: z.string().trim().min(1, "Name is required"),
  value: z.string(),
  filename: z.string(),
  rack: rack.keyZ,
});

export const createFormSchema = z.discriminatedUnion("source", [
  createFieldsZ.extend({
    source: z.literal("stored"),
    value: z.string().min(1, "Value is required"),
  }),
  createFieldsZ.extend({
    source: z.literal("file"),
    filename: z.string().min(1, "File is required"),
  }),
]);

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

export const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  source: "stored",
  value: "",
  filename: "",
  rack: 0,
};

/** A form that creates a secret when the caller saves it. */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  initialValues: ZERO_CREATE_FORM_VALUES,
  schema: createFormSchema,
  update: async ({ client, value: getValue, set }) => {
    const { source, value, filename, rack, ...rest } = getValue();
    const name = rest.name.trim();
    const { key } = await client.secrets.create(
      source === "stored" ? { name, source, value } : { name, source, filename, rack },
    );
    set(createFormPath.key, key);
  },
});

export interface ReplaceValueParams extends Pick<secret.Secret, "key"> {
  value: string;
}

/** Replaces the value of a stored secret. */
export const { useUpdate: useReplaceValue } = Flux.createUpdate<ReplaceValueParams>({
  name: RESOURCE_NAME,
  verbs: verbs.REPLACE,
  update: async ({ client, data }) => {
    await client.secrets.replaceValue(data.key, data.value);
    return data;
  },
});

export interface RenameParams extends Pick<secret.Secret, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.secrets.rename(key, name);
    return data;
  },
});

export type DeleteParams = secret.Key | secret.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.secrets.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
