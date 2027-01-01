// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, query as clientQuery, secret, sift } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "Sift environment";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = sift.environment.RetrieveSingleParams;

/** The Sift environment with the key, with its status. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  sift.environment.Environment
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.sift.environments.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.sift.environments.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.sift.environments.watch(query).getCached(),
});

/** The Sift environments that match the query, with their statuses. */
export const { useResult: useRetrieveMultiple } = Flux.createRetrieve<
  sift.environment.RetrieveRequest,
  sift.environment.Environment[]
>({
  name: "Sift environments",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.sift.environments.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.sift.environments.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.sift.environments.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<
  sift.environment.Environment,
  "key" | "name"
> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.sift.environments.dispatch(
      key,
      sift.environment.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = sift.environment.Key | sift.environment.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.sift.environments.delete(data);
    return data;
  },
});

/**
 * The form values of an environment. A new environment has an empty key. The form needs
 * an API key, and holds an empty one for a stored environment that has none.
 */
export const formSchema = sift.environment.environmentZ.extend({
  key: z.union([sift.environment.keyZ, z.literal("")]),
  apiKey: secret.keyZ.min(1, "API key is required"),
});

export type FormValues = z.infer<typeof formSchema>;

const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "address",
  "transport",
  "apiKey",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  handle: "",
  rack: 0,
  name: "",
  address: { host: "" },
  transport: sift.environment.environmentZ.shape.transport.parse(undefined),
  apiKey: "",
};

const toForm = (environment: sift.environment.Environment): FormValues => ({
  ...environment,
  apiKey: environment.apiKey ?? "",
});

/**
 * The form of a Sift environment. Saving a new environment creates it. Saving a stored
 * one dispatches a set action for each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) =>
    toForm(await client.sift.environments.retrieve(query)),
  getCached: ({ client, query }) => {
    const cached = client.sift.environments.watch(query).getCached();
    return clientQuery.isLive(cached) ? toForm(cached) : undefined;
  },
  update: async ({ value, client, set, stored }) => {
    const { key, status: _, ...data } = value();
    if (primitive.isZero(key)) {
      // The key is set before the create, so a retry sends the same key.
      const created = uuid.create();
      set(formPath.key, created);
      await client.sift.environments.create({ ...data, key: created });
      return;
    }
    // A create whose response was lost stores an environment that the form never saw.
    const [base] =
      stored != null
        ? [stored]
        : await client.sift.environments.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.sift.environments.create({ ...data, key });
      return;
    }
    const edits = actions.diffFields(formSchema, base, data, EDITABLE_FIELDS);
    if (edits.length > 0) await client.sift.environments.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, reset }) =>
    client.sift.environments.onSet((changed) => {
      if (changed.key === key) reset(toForm(changed));
    }),
});
