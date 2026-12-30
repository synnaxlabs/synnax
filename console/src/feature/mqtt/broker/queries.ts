// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, mqtt, query as clientQuery, secret } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "MQTT broker";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = mqtt.broker.RetrieveSingleParams;

/** The MQTT broker with the key, with its status. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  mqtt.broker.Broker
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.mqtt.brokers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.mqtt.brokers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.mqtt.brokers.watch(query).getCached(),
});

/** The MQTT brokers that match the query, with their statuses. */
export const { use: useMultiple } = Flux.createRetrieve<
  mqtt.broker.RetrieveRequest,
  mqtt.broker.Broker[]
>({
  name: "MQTT brokers",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.mqtt.brokers.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.mqtt.brokers.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.mqtt.brokers.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<mqtt.broker.Broker, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.mqtt.brokers.dispatch(
      key,
      mqtt.broker.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = mqtt.broker.Key | mqtt.broker.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.mqtt.brokers.delete(data);
    return data;
  },
});

// The password field holds an empty string for no password, which a broker leaves out.
const formAuthZ = z.discriminatedUnion("type", [
  mqtt.broker.noneAuthZ,
  mqtt.broker.usernameAuthZ.extend({
    password: z.union([secret.keyZ, z.literal("")]),
  }),
]);

/**
 * The form values of a broker. A new broker has an empty key, and a username auth with
 * no password has an empty password.
 */
export const formSchema = mqtt.broker.brokerZ.extend({
  key: z.union([mqtt.broker.keyZ, z.literal("")]),
  auth: formAuthZ,
});

export type FormValues = z.infer<typeof formSchema>;

const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "address",
  "transport",
  "auth",
  "clientId",
  "keepAlive",
  "sparkplug",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  address: { host: "" },
  transport: mqtt.broker.brokerZ.shape.transport.parse(undefined),
  auth: { type: "none" },
  keepAlive: mqtt.broker.brokerZ.shape.keepAlive.parse(undefined),
  sparkplug: mqtt.broker.brokerZ.shape.sparkplug.parse(undefined),
  reads: [],
  writes: [],
  edgeCommands: [],
};

type Stored = Omit<mqtt.broker.Broker, "key" | "status">;

const toForm = (broker: mqtt.broker.Broker): FormValues =>
  broker.auth.type === "username"
    ? { ...broker, auth: { ...broker.auth, password: broker.auth.password ?? "" } }
    : { ...broker, auth: broker.auth };

const fromForm = ({ key: _, status: __, auth, ...rest }: FormValues): Stored => {
  if (auth.type === "none") return { ...rest, auth };
  const { password, ...username } = auth;
  return { ...rest, auth: password === "" ? username : { ...username, password } };
};

/**
 * The form of an MQTT broker. Saving a new broker creates it. Saving a stored one
 * dispatches a set action for each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) =>
    toForm(await client.mqtt.brokers.retrieve(query)),
  getCached: ({ client, query }) => {
    const cached = client.mqtt.brokers.watch(query).getCached();
    return clientQuery.isLive(cached) ? toForm(cached) : undefined;
  },
  update: async ({ value, client, set, stored }) => {
    const values = value();
    const { key } = values;
    const data = fromForm(values);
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
        ? [fromForm(stored)]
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
      if (changed.key === key) reset(toForm(changed));
    }),
});
