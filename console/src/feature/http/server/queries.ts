// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, http, rack, resource } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, type record, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { ICD } from "@/platform/icd";

const RESOURCE_NAME = "HTTP server";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = http.server.RetrieveSingleParams;

/** The HTTP server with the key, with its status, from the typed server table. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  http.server.Server
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.http.servers.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.http.servers.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.http.servers.watch(query).getCached(),
});

/** The server of a task form, for the tooltip of Redeploy. */
export const useRedeployDevice = ICD.createUseRedeployDevice("server", useRetrieve);

export const { useUpdate: useRename } = Flux.createUpdate<
  record.KeyedNamed<http.server.Key>
>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.http.servers.dispatch(
      key,
      http.server.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

/** The HTTP servers that match the query, from the typed server table. */
export const { use: useMultiple } = Flux.createRetrieve<
  http.server.RetrieveRequest,
  http.server.Server[]
>({
  name: "HTTP servers",
  retrieve: async ({ client, query }) =>
    (await client.http.servers.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.http.servers.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.http.servers.watch(query).getCached()?.records,
});

export type DeleteParams = http.server.Key | http.server.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.http.servers.delete(data);
    return data;
  },
});

const IDENTITY_FIELDS = [
  "rack",
  "name",
  "transport",
  "address",
  "basePath",
  "timeout",
  "maxConcurrentRequests",
  "auth",
  "healthCheck",
] as const;

const PICKED = {
  rack: true,
  name: true,
  transport: true,
  address: true,
  basePath: true,
  timeout: true,
  maxConcurrentRequests: true,
  auth: true,
  healthCheck: true,
} as const;

/** The fields of a server that its connect form edits. An empty key is a new server. */
export const formSchema = http.server.serverZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  key: http.server.keyZ.or(z.literal("")),
  status: http.server.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

// The Driver compares the whole body for an empty pointer, so the form asks for one.
const saveSchema = formSchema.check(({ value, issues }) => {
  if (value.healthCheck.response?.pointer !== "") return;
  issues.push({
    code: "custom",
    path: ["healthCheck", "response", "pointer"],
    message: "JSON pointer is required",
    input: value,
  });
});

export const formPath = deep.path<FormValues>();

const DEFAULTS = http.server.serverZ
  .pick({
    basePath: true,
    timeout: true,
    maxConcurrentRequests: true,
    healthCheck: true,
  })
  .parse({});

export const INITIAL_VALUES: FormValues = {
  ...DEFAULTS,
  key: "",
  rack: 0,
  name: "HTTP server",
  transport: { type: "tls", serverTrust: { type: "system_roots" } },
  address: { host: "" },
  auth: { type: "none" },
};

/**
 * The connect form of an HTTP server. A save creates the server when no server has its
 * key, else sets each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: saveSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.http.servers.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...fields } = value();
    let key = formKey;
    let base: Partial<http.server.Server> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.http.servers.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.http.servers.create({ ...fields, key });
      return;
    }
    const edits = actions.diffFields(http.server.serverZ, base, fields, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.http.servers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.http.servers.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, http.server.resourceID(key)))
        return;
      set(formPath.status, http.server.statusZ.parse(changed));
    }),
  ],
});
