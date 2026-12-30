// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, text } from "@synnaxlabs/client";
import { array, deep, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "text style";
const PLURAL_RESOURCE_NAME = "text styles";

export type RetrieveQuery = text.RetrieveSingleParams;

const retrieveSingle = Flux.createRetrieve<RetrieveQuery, text.Style>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.textStyles.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.textStyles.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.textStyles.watch(query).getCached(),
});

const { useEnsure } = retrieveSingle;

/** One text style, kept live. */
export const { useResult } = retrieveSingle;

/** Returns the tombstone of a deleted text style, or null while it is present. */
export const { useTombstone } = retrieveSingle;

export type ListQuery = text.RetrieveMultipleParams;

/** Every text style that the query matches, kept live. */
export const { useResult: useResultList } = Flux.createRetrieve<
  ListQuery,
  text.Style[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.textStyles.watch(query)),
});

const ALL: ListQuery = {};

export interface AmongQuery {
  keys: text.Key[];
}

// Every caller shares the one list of all text styles and selects its own slice.
const { createResultSelector } = Flux.createRetrieve<Partial<AmongQuery>, text.Style[]>(
  {
    name: PLURAL_RESOURCE_NAME,
    ...flux.listReads(({ client }) => client.textStyles.watch(ALL)),
  },
);

/**
 * The loaded text styles among the keys, kept live. The caller re-renders only when one
 * of them changes.
 */
export const useResultAmong = createResultSelector((all, { keys }: AmongQuery) => {
  const wanted = new Set(keys);
  return all.filter((s) => wanted.has(s.key));
}, array.equal);

/** The text styles that the Core ships, with their shipped values. */
export const { useResult: useResultBuiltins } = Flux.createRetrieve<
  Record<string, never>,
  text.Style[]
>({
  name: "built-in text styles",
  retrieve: async ({ client }) => await client.textStyles.retrieveBuiltins(),
});

const nameZ = z.string().refine((name) => name.trim() !== "", "Name is required");

export const createFormSchema = text.styleZ
  .omit({ uses: true })
  .partial({ key: true })
  .extend({ name: nameZ });

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  size: 14,
  weight: 400,
};

/** A form that creates a text style when the caller saves it. */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  initialValues: ZERO_CREATE_FORM_VALUES,
  schema: createFormSchema,
  update: async ({ client, value, reset }) => {
    const { name, ...rest } = value();
    reset(await client.textStyles.create({ ...rest, name: name.trim() }));
  },
});

export const formSchema = text.styleZ
  .pick({ size: true, weight: true })
  .extend({ name: nameZ, color: color.refZ.optional() });

export const formPath = deep.path<z.infer<typeof formSchema>>();

/** A form over the name and the look of a cached text style. */
export const useForm = Flux.createDocumentForm<text.Key, text.Style, typeof formSchema>(
  {
    name: RESOURCE_NAME,
    schema: formSchema,
    domain: (client) => client.textStyles,
    useEnsure,
    toValues: ({ key: _, project: __, ...values }) => values,
  },
);

/** Writes the shipped name and look back onto a built-in text style. */
export const { useUpdate: useRestore } = Flux.createUpdate<text.Style>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, size, weight, color: ref } = data;
    // A dispatch reaches the Core only for a cached text style.
    await client.textStyles.retrieve(key);
    await client.textStyles.dispatch(key, [
      text.set({ path: ["name"], value: name }),
      text.set({ path: ["size"], value: size }),
      text.set({ path: ["weight"], value: weight }),
      ref == null
        ? text.remove({ path: [], key: "color" })
        : text.set({ path: ["color"], value: ref }),
    ]);
    return data;
  },
});

export type DeleteParams = text.Key | text.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.textStyles.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});
