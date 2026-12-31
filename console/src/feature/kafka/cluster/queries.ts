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
import { deep, primitive, uuid } from "@synnaxlabs/x";
import * as z from "zod";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "Kafka cluster";

export type RetrieveQuery = kafka.cluster.RetrieveSingleParams;

/** The Kafka clusters, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useRename, useDelete } =
  Device.createQueries<
    kafka.cluster.Cluster,
    kafka.cluster.RetrieveRequest,
    kafka.cluster.Action
  >({
    name: RESOURCE_NAME,
    pluralName: "Kafka clusters",
    table: (client) => client.kafka.clusters,
    set: kafka.cluster.set,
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
