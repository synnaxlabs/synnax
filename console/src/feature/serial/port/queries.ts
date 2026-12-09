// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, rack, resource, serial } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "Serial port";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = serial.port.RetrieveSingleParams;

/** The serial port with the key, with its status, from the typed port table. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  serial.port.Port
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.serial.ports.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.serial.ports.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.serial.ports.watch(query).getCached(),
});

/** The serial ports that match the query, from the typed port table. */
export const { use: useMultiple } = Flux.createRetrieve<
  serial.port.RetrieveRequest,
  serial.port.Port[]
>({
  name: "Serial ports",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.serial.ports.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.serial.ports.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.serial.ports.watch(query).getCached()?.records,
});

export type DeleteParams = serial.port.Key | serial.port.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.serial.ports.delete(data);
    return data;
  },
});

const IDENTITY_FIELDS = ["rack", "name", "path", "line"] as const;

const PICKED = { rack: true, name: true, path: true, line: true } as const;

/**
 * The fields of a port that its connect form edits. An empty key is a new port. The
 * form labels the path "Port", so its error names the port.
 */
export const formSchema = serial.port.portZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  path: z.string().min(1, "Port is required"),
  key: serial.port.keyZ.or(z.literal("")),
  status: serial.port.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  path: "",
  line: serial.port.lineZ.parse({}),
};

/**
 * The connect form of a serial port. A save creates the port when the Core has no port
 * with the form's key, else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.serial.ports.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...identity } = value();
    let key = formKey;
    let base: Partial<serial.port.Port> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.serial.ports.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.serial.ports.create({ ...identity, key });
      return;
    }
    const edits = actions.diffFields(serial.port.portZ, base, identity, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.serial.ports.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.serial.ports.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, serial.port.resourceID(key)))
        return;
      set(formPath.status, serial.port.statusZ.parse(changed));
    }),
  ],
});
