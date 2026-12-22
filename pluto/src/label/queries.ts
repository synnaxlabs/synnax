// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Declarations of the exports below name the color schema types of the client.
import {
  type color as _color,
  label,
  PathError,
  ranger,
  type resource,
  status,
  type Synnax as Client,
  ValidationError,
} from "@synnaxlabs/client";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, deep, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Flux } from "@/flux";

const RESOURCE_NAME = "label";
const PLURAL_RESOURCE_NAME = "labels";

export type RetrieveQuery = label.RetrieveSingleParams;

export interface EditForParams {
  id: resource.ID;
  added: label.Key[];
  removed: label.Key[];
}

/**
 * Adds and removes labels on a range or a status. The labels it holds that the edit
 * does not name stay in place.
 * @throws {ValidationError} if the resource is not a range or a status.
 */
export const editFor = async (
  client: Client,
  { id, added, removed }: EditForParams,
): Promise<void> => {
  if (id.type === ranger.TYPE_RESOURCE_ID.type)
    return await client.ranges.editLabels(id.key, { added, removed });
  if (id.type === status.TYPE_RESOURCE_ID.type)
    return await client.statuses.editLabels(id.key, { added, removed });
  throw new ValidationError(`cannot label a resource of type ${id.type}`);
};

/** A hook form of {@link editFor}. */
export const { useUpdate: useEditFor } = Flux.createUpdate<EditForParams>({
  name: PLURAL_RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    await editFor(client, data);
    return data;
  },
});

const retrieveSingle = Flux.createRetrieve<RetrieveQuery, label.Label>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) => await client.labels.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.labels.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) => client.labels.watch(key).getCached(),
});

const { useEnsure } = retrieveSingle;

/** Returns the tombstone of a deleted label, or null while it is present. */
export const { useTombstone } = retrieveSingle;

export const createFormSchema = label.labelZ
  .partial({ key: true })
  .extend({ name: z.string().trim().min(1, "Name is required") });

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

/** The values a label create form starts with. The color is a gray that reads on both
 * themes. */
export const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  color: {
    type: "fixed",
    value: color.construct(theme.SYNNAX_LIGHT.colors.gray.l9),
  },
};

/**
 * A form that creates a label when the caller saves it. A name that another label has
 * in any case shows an error at the name field, and the form creates nothing.
 */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  initialValues: ZERO_CREATE_FORM_VALUES,
  schema: createFormSchema,
  update: async ({ client, value, reset }) => {
    const values = value();
    const name = values.name.trim();
    const [taken] = await client.labels.retrieve({
      where: { name: { eq: name, caseInsensitive: true } },
      limit: 1,
    });
    if (taken != null)
      throw new PathError(
        "name",
        new ValidationError(`a label named "${taken.name}" already exists`),
      );
    reset(await client.labels.create({ ...values, name }));
  },
});

export const formSchema = label.labelZ.pick({ name: true, color: true });

/** A form over the name and color of a cached label. */
export const useForm = Flux.createDocumentForm<
  label.Key,
  label.Label,
  typeof formSchema
>({
  name: RESOURCE_NAME,
  schema: formSchema,
  domain: (client) => client.labels,
  useEnsure,
  toValues: ({ name, color }) => ({ name, color }),
});

export type DeleteParams = label.Key | label.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.labels.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export type RetrieveMultipleParams = {
  keys: label.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleParams,
  label.Label[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) =>
    await client.labels.retrieve({ key: keys }),
  onChange: ({ client, query: { keys } }, handler) =>
    client.labels.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.labels.watch(keys).getCached(),
});
