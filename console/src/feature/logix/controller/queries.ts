// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, logix, query as clientQuery, rack } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Device as PlatformDevice } from "@/platform/device";

const RESOURCE_NAME = "Allen-Bradley controller";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = logix.controller.RetrieveSingleParams;

/** The Logix controller with the key, with its status. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  logix.controller.Controller
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.logix.controllers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.logix.controllers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.logix.controllers.watch(query).getCached(),
});

/** The controller of the task form, or undefined with none. */
export const useFromConfig = PlatformDevice.createUseFromConfig(useRetrieve);

/** The Logix controllers that match the query, with their statuses. */
export const { use: useMultiple } = Flux.createRetrieve<
  logix.controller.RetrieveRequest,
  logix.controller.Controller[]
>({
  name: "Allen-Bradley controllers",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.logix.controllers.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.logix.controllers.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.logix.controllers.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<
  logix.controller.Controller,
  "key" | "name"
> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.logix.controllers.dispatch(
      key,
      logix.controller.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = logix.controller.Key | logix.controller.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.logix.controllers.delete(data);
    return data;
  },
});

/** The form values of a controller. A new controller has an empty key. */
export const formSchema = logix.controller.controllerZ.extend({
  key: z.union([logix.controller.keyZ, z.literal("")]),
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "address",
  "path",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  address: { host: "" },
  path: "1,0",
  reads: [],
  writes: [],
};

type Stored = Omit<logix.controller.Controller, "key" | "status">;

const fromForm = ({ key: _, status: __, ...rest }: FormValues): Stored => rest;

/**
 * The form of a Logix controller. Saving a new controller creates it. Saving a stored
 * one dispatches a set action for each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) => await client.logix.controllers.retrieve(query),
  getCached: ({ client, query }) => {
    const cached = client.logix.controllers.watch(query).getCached();
    return clientQuery.isLive(cached) ? cached : undefined;
  },
  update: async ({ value, client, set, stored }) => {
    const values = value();
    const { key } = values;
    const data = fromForm(values);
    if (primitive.isZero(key)) {
      // The key is set before the create, so a retry sends the same key.
      const created = uuid.create();
      set(formPath.key, created);
      await client.logix.controllers.create({ ...data, key: created });
      return;
    }
    // A create whose response was lost leaves a stored controller that the form never
    // saw.
    const [base] =
      stored != null
        ? [fromForm(stored)]
        : await client.logix.controllers.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.logix.controllers.create({ ...data, key });
      return;
    }
    const edits: logix.controller.Action[] = actions.diffFields(
      formSchema,
      base,
      data,
      EDITABLE_FIELDS,
    );
    if (edits.length > 0) await client.logix.controllers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, reset }) =>
    client.logix.controllers.onSet((changed) => {
      if (changed.key === key) reset(changed);
    }),
});
