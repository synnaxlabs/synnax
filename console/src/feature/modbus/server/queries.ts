// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, modbus, rack, resource } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, type record, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Device as PlatformDevice } from "@/platform/device";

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

export const { useUpdate: useRename } = Flux.createUpdate<
  record.KeyedNamed<modbus.server.Key>
>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.modbus.servers.dispatch(
      key,
      modbus.server.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

/** The server that the task form's config names, or undefined until it resolves. */
export const useFromConfig = PlatformDevice.createUseFromConfig(useRetrieve);

export type DeleteParams = modbus.server.Key | modbus.server.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.modbus.servers.delete(data);
    return data;
  },
});

const IDENTITY_FIELDS = ["rack", "name", "connection", "requestPolicy"] as const;

const PICKED = {
  rack: true,
  name: true,
  connection: true,
  requestPolicy: true,
} as const;

/** The fields of a server that its connect form edits. An empty key is a new server. */
export const formSchema = modbus.server.serverZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  key: modbus.server.keyZ.or(z.literal("")),
  status: modbus.server.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

const BASE_CONNECTION = modbus.server.baseConnectionZ.parse({});

/**
 * The connection that a server starts with on each transport. The address is blank, so
 * the form asks for it.
 */
export const INITIAL_CONNECTIONS: Record<
  modbus.server.ConnectionType,
  modbus.server.Connection
> = {
  tcp: {
    ...BASE_CONNECTION,
    transport: "tcp",
    address: { host: "", port: 502 },
    unitId: 255,
  },
  rtu: {
    ...BASE_CONNECTION,
    transport: "rtu",
    serialPort: "",
    baudRate: modbus.server.BaudRate.b19200,
    parity: "even",
    stopBits: modbus.server.StopBits.one,
    unitId: 1,
  },
};

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "Modbus server",
  connection: INITIAL_CONNECTIONS.tcp,
  requestPolicy: modbus.server.requestPolicyZ.parse({}),
};

/**
 * The connect form of a Modbus server. A save creates the server when the Core has no
 * server with the form's key, else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.modbus.servers.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...identity } = value();
    let key = formKey;
    let base: Partial<modbus.server.Server> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.modbus.servers.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.modbus.servers.create({ ...identity, key });
      return;
    }
    const edits = actions.diffFields(modbus.server.serverZ, base, identity, [
      ...IDENTITY_FIELDS,
    ]);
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
