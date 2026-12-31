// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, can, rack, resource } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, type record, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "CAN bus";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = can.bus.RetrieveSingleParams;

/** The CAN bus with the key, with its status, from the typed bus table. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  can.bus.Bus
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.can.buses.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.can.buses.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.can.buses.watch(query).getCached(),
});

/** The CAN buses that match the query, from the typed bus table. */
export const { use: useMultiple } = Flux.createRetrieve<
  can.bus.RetrieveRequest,
  can.bus.Bus[]
>({
  name: "CAN buses",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.can.buses.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.can.buses.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) => client.can.buses.watch(query).getCached()?.records,
});

export type DeleteParams = can.bus.Key | can.bus.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.can.buses.delete(data);
    return data;
  },
});

export const { useUpdate: useRename } = Flux.createUpdate<
  record.KeyedNamed<can.bus.Key>
>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.can.buses.dispatch(key, can.bus.set({ path: ["name"], value: name }));
    return data;
  },
});

const IDENTITY_FIELDS = [
  "rack",
  "name",
  "adapter",
  "bitrate",
  "fd",
  "listenOnly",
] as const;

const PICKED = {
  rack: true,
  name: true,
  adapter: true,
  bitrate: true,
  fd: true,
  listenOnly: true,
} as const;

const pickedZ = z.string().min(1, "Interface is required");

// A vendor's adapter has no identity until a person picks an interface, which sets a
// valid one.
const adapterZ = z.discriminatedUnion("backend", [
  can.bus.socketcanAdapterZ,
  can.bus.kvaserAdapterZ.extend({ ean: pickedZ }),
  can.bus.gsUSBAdapterZ.extend({ serial: pickedZ }),
]);

/** The fields of a bus that its connect form edits. An empty key is a new bus. */
export const formSchema = can.bus.busZ.pick(PICKED).extend({
  adapter: adapterZ,
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  key: can.bus.keyZ.or(z.literal("")),
  status: can.bus.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

/** The adapter of each backend before a person enters an interface. */
export const EMPTY_ADAPTERS: Record<can.bus.Backend, can.bus.Adapter> = {
  socketcan: { backend: "socketcan", interface: "" },
  kvaser: { backend: "kvaser", ean: "", serial: 0, interface: 0 },
  gs_usb: { backend: "gs_usb", serial: "", interface: 0 },
};

export const INITIAL_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  adapter: EMPTY_ADAPTERS.socketcan,
  bitrate: can.bus.busZ.shape.bitrate.parse(undefined),
  listenOnly: false,
};

/**
 * The connect form of a CAN bus. A save creates the bus when the Core has no bus with
 * the form's key, else sets each identity field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.can.buses.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...identity } = value();
    let key = formKey;
    let base: Partial<can.bus.Bus> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.can.buses.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.can.buses.create({ ...identity, key });
      return;
    }
    const edits = actions.diffFields(can.bus.busZ, base, identity, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.can.buses.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.can.buses.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, can.bus.resourceID(key))) return;
      set(formPath.status, can.bus.statusZ.parse(changed));
    }),
  ],
});
