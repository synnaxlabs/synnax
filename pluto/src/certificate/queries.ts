// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { certificate, rack } from "@synnaxlabs/client";
import { deep, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Flux } from "@/flux";

const RESOURCE_NAME = "certificate";
const PLURAL_RESOURCE_NAME = "certificates";

export type ListQuery = certificate.RetrieveMultipleParams;

/** Lists certificates by name, unless the query sets an order. */
export const useList = ({
  query,
  ...rest
}: Omit<
  Flux.UseListParams<ListQuery, certificate.Certificate>,
  "name"
> = {}): Flux.UseListReturn<certificate.Key, certificate.Certificate> =>
  Flux.useList((client) => client.certificates, {
    ...rest,
    name: PLURAL_RESOURCE_NAME,
    query: query === null ? null : { order: { field: "name" }, ...query },
  });

export type RetrieveQuery = certificate.RetrieveSingleParams;

export const { use, useResult } = Flux.createRetrieve<
  RetrieveQuery,
  certificate.Certificate
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) =>
    await client.certificates.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.certificates.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) => client.certificates.watch(key).getCached(),
});

// The form holds the fields of both sources, so a switch keeps what was entered.
const createFieldsZ = z.object({
  key: certificate.keyZ.optional(),
  name: z.string().trim().min(1, "Name is required"),
  pem: z.string(),
  privateKeyPem: z.string(),
  path: z.string(),
  privateKeyFile: z.string(),
  rack: rack.keyZ,
  /** The file that the user browsed to, with the details that the rack read from it. */
  picked: z
    .object({ path: z.string(), details: certificate.detailsZ.optional() })
    .optional(),
});

const createStoredZ = createFieldsZ.extend({
  source: z.literal("stored"),
  pem: z.string().trim().min(1, "Certificate is required"),
});

const createFileZ = createFieldsZ.extend({
  source: z.literal("file"),
  path: z.string().trim().min(1, "Certificate file is required"),
});

export const createFormSchema = z.discriminatedUnion("privateKeyRequired", [
  z.discriminatedUnion("source", [
    createStoredZ.extend({ privateKeyRequired: z.literal(false) }),
    createFileZ.extend({ privateKeyRequired: z.literal(false) }),
  ]),
  z.discriminatedUnion("source", [
    createStoredZ.extend({
      privateKeyRequired: z.literal(true),
      privateKeyPem: z.string().trim().min(1, "Private key is required"),
    }),
    createFileZ.extend({
      privateKeyRequired: z.literal(true),
      privateKeyFile: z.string().min(1, "Private key file is required"),
    }),
  ]),
]);

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

export const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  source: "stored",
  pem: "",
  privateKeyPem: "",
  path: "",
  privateKeyFile: "",
  rack: 0,
  privateKeyRequired: false,
};

const newOf = (values: z.infer<typeof createFormSchema>): certificate.New => {
  const { source, pem, privateKeyPem, privateKeyFile, rack, picked } = values;
  const name = values.name.trim();
  if (source === "stored")
    return {
      name,
      source,
      pem,
      privateKeyPem: privateKeyPem.trim() === "" ? undefined : privateKeyPem,
    };
  const path = values.path.trim();
  return {
    name,
    source,
    path,
    privateKeyFile: privateKeyFile === "" ? undefined : privateKeyFile,
    // A path typed by hand gets its details at the first connect.
    details: picked?.path === path ? picked.details : undefined,
    rack,
  };
};

// The labels of the fields whose key is not their label in words.
const CREATE_LABELS: Partial<Record<string, string>> = {
  pem: "Certificate",
  privateKeyPem: "Private key",
  path: "Certificate file",
};

/** A form that creates a certificate when the caller saves it. */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  initialValues: ZERO_CREATE_FORM_VALUES,
  schema: createFormSchema,
  refusalText: (path, message) => {
    const label = CREATE_LABELS[path];
    return label == null ? null : Flux.refusalText(label, message);
  },
  update: async ({ client, value, set }) => {
    const { key } = await client.certificates.create(newOf(value()));
    set(createFormPath.key, key);
  },
});

export interface RenameParams extends Pick<certificate.Certificate, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.certificates.rename(key, name);
    return data;
  },
});

export type DeleteParams = certificate.Key | certificate.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.certificates.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
