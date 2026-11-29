// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, modbus, resource } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, verbs } from "@synnaxlabs/x";
import { z } from "zod";

const RESOURCE_NAME = "Modbus server";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = modbus.server.RetrieveSingleParams;

/** The Modbus server with the key, with its status, from the typed server table. */
export const { useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  modbus.server.Server
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.modbus.servers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.modbus.servers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.modbus.servers.watch(query).getCached(),
});

export type DeleteParams = modbus.server.Key | modbus.server.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.modbus.servers.delete(data);
    return data;
  },
});

/** The fields of a server that its connect form edits. An empty key is a new server. */
export const formSchema = modbus.server.identityZ.extend({
  key: modbus.server.keyZ.or(z.literal("")),
  status: modbus.server.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

const IDENTITY_FIELDS: Array<keyof modbus.server.Identity> = [
  "rack",
  "name",
  "connection",
  "requestPolicy",
];

/** The connection that a server starts with on each transport. */
export const INITIAL_CONNECTIONS: Record<
  modbus.server.ConnectionType,
  modbus.server.Connection
> = {
  tcp: modbus.server.tcpConnectionZ.parse({
    transport: "tcp",
    address: { host: "", port: 502 },
  }),
  rtu: modbus.server.rtuConnectionZ.parse({ transport: "rtu", serialPort: "" }),
};

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "Modbus server",
  connection: INITIAL_CONNECTIONS.tcp,
  requestPolicy: modbus.server.requestPolicyZ.parse({}),
};

/**
 * The connect form of a Modbus server. A save creates the server when the key is empty,
 * else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.modbus.servers.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key, status: _, ...identity } = value();
    if (stored == null || primitive.isZero(key)) {
      const created = await client.modbus.servers.create(identity);
      set(formPath.key, created.key);
      return;
    }
    const edits = actions.diffFields(
      modbus.server.serverZ,
      stored,
      identity,
      IDENTITY_FIELDS,
    );
    if (edits.length > 0) await client.modbus.servers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.modbus.servers.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, modbus.server.resourceID(key)))
        return;
      set(formPath.status, modbus.server.statusZ.parse(changed));
    }),
  ],
});
