// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, group, type query } from "@synnaxlabs/client";
import { array, color as xcolor, deep, fractional, verbs } from "@synnaxlabs/x";
import * as z from "zod";

import { color as aetherColor } from "@/color/aether";
import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

const RESOURCE_NAME = "color";
const PLURAL_RESOURCE_NAME = "colors";

export type RetrieveQuery = color.RetrieveSingleParams;

export const { use: useRetrieve, useResult } = Flux.createRetrieve<
  RetrieveQuery,
  color.Named
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) => await client.colors.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.colors.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) => client.colors.watch(key).getCached(),
});

export type RetrieveMultipleQuery = {
  keys: color.Key[];
};

export const { use: useRetrieveMultiple, useResult: useResultMultiple } =
  Flux.createRetrieve<RetrieveMultipleQuery, color.Named[]>({
    name: PLURAL_RESOURCE_NAME,
    retrieve: async ({ client, query: { keys } }) => await client.colors.retrieve(keys),
    onChange: ({ client, query: { keys } }, handler) =>
      client.colors.watch(keys).onChange(handler),
    getCached: ({ client, query: { keys } }) => client.colors.watch(keys).getCached(),
  });

const retrieveSingle = Flux.createRetrieve<RetrieveQuery, color.Named>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) => await client.colors.retrieve(key),
  onChange: ({ client, query: { key } }, handler) =>
    client.colors.watch(key).onChange(handler),
  getCached: ({ client, query: { key } }) => client.colors.watch(key).getCached(),
});

const { useEnsure } = retrieveSingle;

/** Returns the tombstone of a deleted color, or null while it is present. */
export const { useTombstone } = retrieveSingle;

export type ListQuery = aetherColor.ListQuery;

/** Every named color that the query matches, kept live. */
export const { useResult: useResultList } = Flux.createRetrieve<
  ListQuery,
  color.Named[]
>(aetherColor.listDefinition);

const ALL: ListQuery = {};

// Every caller shares the one list of all named colors and selects its own slice.
const { createResultSelector } = Flux.createRetrieve<
  Partial<RetrieveMultipleQuery>,
  color.Named[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client }) => client.colors.watch(ALL)),
});

/**
 * The loaded named colors among the keys, kept live. The caller re-renders only when
 * one of them changes.
 */
export const useResultAmong = createResultSelector(
  (all, { keys }: RetrieveMultipleQuery) => {
    const wanted = new Set(keys);
    return all.filter((c) => wanted.has(c.key));
  },
  array.equal,
);

/**
 * The series colors in palette order, kept live. The caller re-renders only when one of
 * them changes.
 */
export const useResultSeries = createResultSelector(
  (all) => all.filter((c) => c.group === color.SERIES_PALETTE).sort(color.compare),
  array.equal,
);

/** The named colors that the Core ships, with their shipped values. */
export const { useResult: useResultBuiltins } = Flux.createRetrieve<
  Record<string, never>,
  color.Named[]
>({
  name: "built-in colors",
  retrieve: async ({ client }) => await client.colors.retrieveBuiltins(),
});

const nameZ = z.string().refine((name) => name.trim() !== "", "Name is required");

export const createFormSchema = color.namedZ
  .partial({ key: true })
  .extend({ name: nameZ });

export const createFormPath = deep.path<z.infer<typeof createFormSchema>>();

const ZERO_CREATE_FORM_VALUES: z.infer<typeof createFormSchema> = {
  name: "",
  light: xcolor.construct("#000000"),
};

/** A form that creates a named color when the caller saves it. */
export const useCreateForm = Flux.createForm<null, typeof createFormSchema>({
  name: RESOURCE_NAME,
  initialValues: ZERO_CREATE_FORM_VALUES,
  schema: createFormSchema,
  update: async ({ client, value, reset }) => {
    const { name, ...rest } = value();
    reset(await client.colors.create({ ...rest, name: name.trim() }));
  },
});

export const formSchema = color.namedZ
  .pick({ name: true, light: true, dark: true })
  .extend({ name: nameZ });

export const formPath = deep.path<z.infer<typeof formSchema>>();

/** A form over the name and values of a cached named color. */
export const useForm = Flux.createDocumentForm<
  color.Key,
  color.Named,
  typeof formSchema
>({
  name: RESOURCE_NAME,
  schema: formSchema,
  domain: (client) => client.colors,
  useEnsure,
  toValues: ({ name, light, dark }) => ({ name, light, dark }),
});

/**
 * Creates a named color. With no position, it goes after every color of its palette
 * that has a position, and the colors with no position stay after it.
 */
export const { useUpdate: useCreate } = Flux.createUpdate<color.New, color.Named>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ client, data }) => {
    const opts: query.NameOptions = { renameIfTaken: true };
    if (data.position != null) return await client.colors.create(data, opts);
    const where = data.group == null ? { grouped: false } : { groups: [data.group] };
    const last = (await client.colors.retrieve({ where }))
      .filter((c) => c.position != null)
      .sort(color.compare)
      .at(-1);
    const position = fractional.keyBetween(last?.position ?? null, null);
    return await client.colors.create({ ...data, position }, opts);
  },
});

export interface RenameParams extends Pick<color.Named, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    // A dispatch reaches the Core only for a cached named color.
    await client.colors.retrieve(key);
    await client.colors.dispatch(key, color.set({ path: ["name"], value: name }));
    return data;
  },
});

export interface MoveParams extends Pick<color.Named, "key"> {
  /** The fractional index key of the new place in the palette. */
  position: string;
}

/** Moves named colors to new places in their palettes, in one transaction. */
export const { useUpdate: useMove } = Flux.createUpdate<MoveParams[]>({
  name: PLURAL_RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.batch.send(
      data.map(({ key, position }) => client.colors.setPositionRequest(key, position)),
      { onOptimistic: async () => await onOptimisticComplete(data) },
    );
    return data;
  },
});

/** Writes the shipped name and values back onto a built-in named color. */
export const { useUpdate: useRestore } = Flux.createUpdate<color.Named>({
  name: RESOURCE_NAME,
  verbs: verbs.UPDATE,
  update: async ({ client, data }) => {
    const { key, name, light, dark } = data;
    await client.colors.retrieve(key);
    await client.colors.dispatch(key, [
      color.set({ path: ["name"], value: name }),
      color.set({ path: ["light"], value: light }),
      dark == null
        ? color.remove({ path: [], key: "dark" })
        : color.set({ path: ["dark"], value: dark }),
    ]);
    return data;
  },
});

export type DeleteParams = color.Key | color.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.colors.delete(data, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export const createPaletteFormSchema = z.object({
  key: group.keyZ.optional(),
  name: z.string().trim().min(1, "Name is required"),
});

export const createPaletteFormPath =
  deep.path<z.infer<typeof createPaletteFormSchema>>();

/** A form that creates a palette with no colors when the caller saves it. */
export const useCreatePaletteForm = Flux.createForm<
  null,
  typeof createPaletteFormSchema
>({
  name: "palette",
  initialValues: { name: "" },
  schema: createPaletteFormSchema,
  update: async ({ client, value, set }) => {
    const { key } = await client.groups.create({
      name: value().name.trim(),
      scope: color.TYPE_RESOURCE_ID.type,
    });
    set(createPaletteFormPath.key, key);
  },
});

export interface DeletePaletteParams {
  palette: group.Key;
  /** The named colors in the palette. */
  colors: color.Key[];
}

/** Deletes a palette and its named colors in one transaction. */
export const { useUpdate: useDeletePalette } = Flux.createUpdate<DeletePaletteParams>({
  name: "palette",
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    await client.batch.send(
      [
        client.colors.deleteRequest(data.colors),
        client.groups.deleteRequest(data.palette),
      ],
      { onOptimistic: async () => await onOptimisticComplete(data) },
    );
    return data;
  },
});
