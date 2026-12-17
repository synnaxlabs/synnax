// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, rack, resource, tcp } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, net, primitive, type record, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Address } from "@/platform/address";

const RESOURCE_NAME = "TCP server";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = tcp.server.RetrieveSingleParams;

/**
 * The TCP server with the key, with its status, from the typed server table. `use`
 * suspends until it loads.
 */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  tcp.server.Server
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.tcp.servers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.tcp.servers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.tcp.servers.watch(query).getCached(),
});

export const { useUpdate: useRename } = Flux.createUpdate<
  record.KeyedNamed<tcp.server.Key>
>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.tcp.servers.dispatch(
      key,
      tcp.server.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

/** The TCP servers that match the query, with their statuses. */
export const { use: useMultiple } = Flux.createRetrieve<
  tcp.server.RetrieveRequest,
  tcp.server.Server[]
>({
  name: "TCP servers",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.tcp.servers.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.tcp.servers.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.tcp.servers.watch(query).getCached()?.records,
});

export type DeleteParams = tcp.server.Key | tcp.server.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.tcp.servers.delete(data);
    return data;
  },
});

const IDENTITY_FIELDS = ["rack", "name", "address"] as const;

const PICKED = { rack: true, name: true, address: true } as const;

/** The fields of a server that its connect form edits. An empty key is a new server. */
export const formSchema = tcp.server.serverZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  key: tcp.server.keyZ.or(z.literal("")),
  address: net.endpointZ.extend({ port: Address.portZ }),
  status: tcp.server.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  address: { host: "", port: 0 },
};

/**
 * The connect form of a TCP server. A save creates the server when the Core has no
 * server with the form's key, else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.tcp.servers.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...identity } = value();
    let key = formKey;
    let base: Partial<tcp.server.Server> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.tcp.servers.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.tcp.servers.create({ ...identity, key });
      return;
    }
    const edits = actions.diffFields(tcp.server.serverZ, base, identity, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.tcp.servers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.tcp.servers.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, tcp.server.resourceID(key)))
        return;
      set(formPath.status, tcp.server.statusZ.parse(changed));
    }),
  ],
});
