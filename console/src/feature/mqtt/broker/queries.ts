// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, mqtt, query as clientQuery } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid } from "@synnaxlabs/x";
import * as z from "zod";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "MQTT broker";

export type RetrieveQuery = mqtt.broker.RetrieveSingleParams;

/** The MQTT brokers, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useRename, useDelete } =
  Device.createQueries<
    mqtt.broker.Broker,
    mqtt.broker.RetrieveRequest,
    mqtt.broker.Action
  >({
    name: RESOURCE_NAME,
    pluralName: "MQTT brokers",
    table: (client) => client.mqtt.brokers,
    set: mqtt.broker.set,
  });

/** The form values of a broker. A new broker has an empty key. */
export const formSchema = mqtt.broker.brokerZ.extend({
  key: z.union([mqtt.broker.keyZ, z.literal("")]),
});

export type FormValues = z.infer<typeof formSchema>;

const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "address",
  "transport",
  "auth",
  "clientID",
  "keepAlive",
  "sparkplug",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  handle: "",
  rack: 0,
  name: "",
  address: { host: "" },
  transport: mqtt.broker.brokerZ.shape.transport.parse(undefined),
  auth: { type: "none" },
  keepAlive: mqtt.broker.brokerZ.shape.keepAlive.parse(undefined),
  sparkplug: mqtt.broker.brokerZ.shape.sparkplug.parse(undefined),
};

/**
 * The form of an MQTT broker. Saving a new broker creates it. Saving a stored one
 * dispatches a set action for each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) => await client.mqtt.brokers.retrieve(query),
  getCached: ({ client, query }) => {
    const cached = client.mqtt.brokers.watch(query).getCached();
    return clientQuery.isLive(cached) ? cached : undefined;
  },
  update: async ({ value, client, set, stored }) => {
    const { key, status: _, ...data } = value();
    if (primitive.isZero(key)) {
      // The key is set before the create, so a retry sends the same key.
      const created = uuid.create();
      set(formPath.key, created);
      await client.mqtt.brokers.create({ ...data, key: created });
      return;
    }
    // A create whose response was lost leaves a stored broker that the form never saw.
    const [base] =
      stored != null
        ? [stored]
        : await client.mqtt.brokers.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.mqtt.brokers.create({ ...data, key });
      return;
    }
    const edits = actions.diffFields(formSchema, base, data, EDITABLE_FIELDS);
    if (edits.length > 0) await client.mqtt.brokers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, reset }) =>
    client.mqtt.brokers.onSet((changed) => {
      if (changed.key === key) reset(changed);
    }),
});
