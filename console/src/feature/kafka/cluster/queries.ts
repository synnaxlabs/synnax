// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, kafka, query as clientQuery } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "Kafka cluster";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = kafka.cluster.RetrieveSingleParams;

/** The Kafka cluster with the key, with its status. `use` suspends until it loads. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  kafka.cluster.Cluster
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.kafka.clusters.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.kafka.clusters.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.kafka.clusters.watch(query).getCached(),
});

/** The Kafka clusters that match the query, with their statuses. */
export const { use: useMultiple } = Flux.createRetrieve<
  kafka.cluster.RetrieveRequest,
  kafka.cluster.Cluster[]
>({
  name: "Kafka clusters",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.kafka.clusters.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.kafka.clusters.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.kafka.clusters.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<kafka.cluster.Cluster, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.kafka.clusters.dispatch(
      key,
      kafka.cluster.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = kafka.cluster.Key | kafka.cluster.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.kafka.clusters.delete(data);
    return data;
  },
});

/** The form values of a cluster. A new cluster has an empty key. */
export const formSchema = kafka.cluster.clusterZ.extend({
  key: z.union([kafka.cluster.keyZ, z.literal("")]),
});

export type FormValues = z.infer<typeof formSchema>;

const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "brokers",
  "transport",
  "auth",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  handle: "",
  rack: 0,
  name: "",
  brokers: [{ host: "" }],
  transport: kafka.cluster.clusterZ.shape.transport.parse(undefined),
  auth: kafka.cluster.clusterZ.shape.auth.parse(undefined),
};

/**
 * The form of a Kafka cluster. Saving a new cluster creates it. Saving a stored one
 * dispatches a set action for each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) => await client.kafka.clusters.retrieve(query),
  getCached: ({ client, query }) => {
    const cached = client.kafka.clusters.watch(query).getCached();
    return clientQuery.isLive(cached) ? cached : undefined;
  },
  update: async ({ value, client, set, stored }) => {
    const { key, status: _, ...data } = value();
    if (primitive.isZero(key)) {
      // The key is set before the create, so a retry sends the same key.
      const created = uuid.create();
      set(formPath.key, created);
      await client.kafka.clusters.create({ ...data, key: created });
      return;
    }
    // A create whose response was lost leaves a stored cluster that the form never saw.
    const [base] =
      stored != null
        ? [stored]
        : await client.kafka.clusters.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.kafka.clusters.create({ ...data, key });
      return;
    }
    const edits = actions.diffFields(formSchema, base, data, EDITABLE_FIELDS);
    if (edits.length > 0) await client.kafka.clusters.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, reset }) =>
    client.kafka.clusters.onSet((changed) => {
      if (changed.key === key) reset(changed);
    }),
});
