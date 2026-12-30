// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { actions, query as clientQuery, rack, rtsp, secret } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, primitive, uuid, verbs } from "@synnaxlabs/x";
import * as z from "zod";

const RESOURCE_NAME = "RTSP camera";

const BASE_QUERY = { includeStatus: true } as const;

export type RetrieveQuery = rtsp.camera.RetrieveSingleParams;

/** The RTSP camera with the key, with its status. */
export const { use, useResult: useRetrieve } = Flux.createRetrieve<
  RetrieveQuery,
  rtsp.camera.Camera
>({
  name: RESOURCE_NAME,
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) => await client.rtsp.cameras.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.rtsp.cameras.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.rtsp.cameras.watch(query).getCached(),
});

/** The RTSP cameras that match the query, with their statuses. */
export const { use: useMultiple } = Flux.createRetrieve<
  rtsp.camera.RetrieveRequest,
  rtsp.camera.Camera[]
>({
  name: "RTSP cameras",
  normalizeQuery: (query) => ({ ...BASE_QUERY, ...query }),
  retrieve: async ({ client, query }) =>
    (await client.rtsp.cameras.watch(query).retrieve()).records,
  onChange: ({ client, query }, handler) =>
    client.rtsp.cameras.watch(query).onChange((w) => handler(w?.records)),
  getCached: ({ client, query }) =>
    client.rtsp.cameras.watch(query).getCached()?.records,
});

export interface RenameParams extends Pick<rtsp.camera.Camera, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.rtsp.cameras.dispatch(
      key,
      rtsp.camera.set({ path: ["name"], value: name }),
    );
    return data;
  },
});

export type DeleteParams = rtsp.camera.Key | rtsp.camera.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await client.rtsp.cameras.delete(data);
    return data;
  },
});

// The password field holds an empty string for no password, which a camera leaves out.
const formAuthZ = z.discriminatedUnion("type", [
  rtsp.camera.noneAuthZ,
  rtsp.camera.usernameAuthZ.extend({
    password: z.union([secret.keyZ, z.literal("")]),
  }),
]);

/**
 * The form values of a camera. A new camera has an empty key, and a username auth with
 * no password has an empty password. `removedReads` holds the keys of the streams that
 * a save removes, so a save never removes a stream that another client just added.
 */
export const formSchema = rtsp.camera.cameraZ.extend({
  key: z.union([rtsp.camera.keyZ, z.literal("")]),
  rack: rack.keyZ.refine((v) => v !== 0, "Driver is required"),
  auth: formAuthZ,
  removedReads: z.array(z.string()),
});

export type FormValues = z.infer<typeof formSchema>;

export const formPath = deep.path<FormValues>();

const EDITABLE_FIELDS: Array<keyof FormValues & string> = [
  "name",
  "rack",
  "address",
  "transport",
  "auth",
];

export const ZERO_FORM_VALUES: FormValues = {
  key: "",
  rack: 0,
  name: "",
  address: { host: "" },
  transport: rtsp.camera.cameraZ.shape.transport.parse(undefined),
  auth: { type: "none" },
  reads: [],
  removedReads: [],
};

type Stored = Omit<rtsp.camera.Camera, "key" | "status">;

const toForm = ({ auth, ...rest }: rtsp.camera.Camera): FormValues => ({
  ...rest,
  auth: auth.type === "username" ? { ...auth, password: auth.password ?? "" } : auth,
  removedReads: [],
});

const fromForm = ({
  key: _,
  status: __,
  removedReads: ___,
  auth,
  ...rest
}: FormValues): Stored => {
  if (auth.type === "none") return { ...rest, auth };
  const { password, ...username } = auth;
  return { ...rest, auth: password === "" ? username : { ...username, password } };
};

/**
 * The form of an RTSP camera. Saving a new camera creates it. Saving a stored one
 * dispatches a set action for each field that changed, and a remove action for each
 * removed stream.
 */
export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: ZERO_FORM_VALUES,
  retrieve: async ({ client, query }) =>
    toForm(await client.rtsp.cameras.retrieve(query)),
  getCached: ({ client, query }) => {
    const cached = client.rtsp.cameras.watch(query).getCached();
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
      await client.rtsp.cameras.create({ ...data, key: created });
      return;
    }
    // A create whose response was lost leaves a stored camera that the form never saw.
    const [base] =
      stored != null
        ? [fromForm(stored)]
        : await client.rtsp.cameras.retrieve({ where: { key: { eq: key } } });
    if (base == null) {
      await client.rtsp.cameras.create({ ...data, key });
      return;
    }
    const edits: rtsp.camera.Action[] = [
      ...actions.diffFields(formSchema, base, data, EDITABLE_FIELDS),
      ...values.removedReads.map((key) => rtsp.camera.remove({ path: ["reads"], key })),
    ];
    if (edits.length > 0) await client.rtsp.cameras.dispatch(key, edits);
  },
  mountListeners: ({ client, query: { key }, reset }) =>
    client.rtsp.cameras.onSet((changed) => {
      if (changed.key === key) reset(toForm(changed));
    }),
});
