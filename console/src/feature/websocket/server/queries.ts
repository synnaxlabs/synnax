// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, rack, resource, websocket } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid } from "@synnaxlabs/x";
import * as z from "zod";

import { Device } from "@/platform/device";

const RESOURCE_NAME = "WebSocket server";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = websocket.server.RetrieveSingleParams;

/** The WebSocket servers, with their statuses. `use` suspends until one loads. */
export const { use, useRetrieve, useMultiple, useRename, useDelete } =
  Device.createQueries<
    websocket.server.Server,
    websocket.server.RetrieveRequest,
    websocket.server.Action
  >({
    name: RESOURCE_NAME,
    pluralName: "WebSocket servers",
    table: (client) => client.websocket.servers,
    set: websocket.server.set,
  });

const IDENTITY_FIELDS = [
  "rack",
  "name",
  "transport",
  "address",
  "path",
  "query",
  "auth",
  "headers",
  "maxMessageSize",
] as const;

const PICKED = {
  rack: true,
  name: true,
  transport: true,
  address: true,
  path: true,
  query: true,
  auth: true,
  headers: true,
  maxMessageSize: true,
} as const;

/** The fields of a server that its connect form edits. An empty key is a new server. */
export const formSchema = websocket.server.serverZ.pick(PICKED).extend({
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  key: websocket.server.keyZ.or(z.literal("")),
  status: websocket.server.statusZ.optional(),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

const DEFAULTS = websocket.server.serverZ
  .pick({
    transport: true,
    path: true,
    query: true,
    auth: true,
    headers: true,
    maxMessageSize: true,
  })
  .parse({});

export const INITIAL_VALUES: FormValues = {
  ...DEFAULTS,
  key: "",
  rack: 0,
  name: "",
  address: { host: "" },
};

/**
 * The connect form of a WebSocket server. A save creates the server when the Core has
 * no server with the form's key, else sets each field that changed.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.websocket.servers.retrieve(query),
  update: async ({ client, value, set, stored }) => {
    const { key: formKey, status: _, ...fields } = value();
    let key = formKey;
    let base: Partial<websocket.server.Server> | undefined = stored;
    if (base == null)
      if (primitive.isZero(key)) {
        key = uuid.create();
        set(formPath.key, key);
      } else
        // An earlier create with this key may have committed before its reply was lost.
        [base] = await client.websocket.servers.retrieve({
          where: { key: { eq: key } },
        });
    if (base == null) {
      await client.websocket.servers.create({ ...fields, key });
      return;
    }
    const edits = actions.diffFields(websocket.server.serverZ, base, fields, [
      ...IDENTITY_FIELDS,
    ]);
    if (edits.length > 0) await client.websocket.servers.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, get, reset, set }) => [
    client.websocket.servers.onSet((changed) => {
      if (changed.key !== key) return;
      const status = get(formPath.status, { optional: true })?.value;
      reset(formSchema.parse({ ...changed, status }));
    }),
    client.statuses.onSet((changed) => {
      const { owner } = changed;
      if (owner == null || !resource.idsEqual(owner, websocket.server.resourceID(key)))
        return;
      set(formPath.status, websocket.server.statusZ.parse(changed));
    }),
  ],
});
