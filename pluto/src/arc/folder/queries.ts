// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, PathError, query, status, type Synnax } from "@synnaxlabs/client";
import { strings, verbs } from "@synnaxlabs/x";

import { Flux } from "@/flux";
import { flux } from "@/flux/aether";

export const RESOURCE_NAME = "folder";
const PLURAL_RESOURCE_NAME = "folders";

export type RetrieveRootQuery = Record<string, never>;

/** Returns the key of the folder that holds every other folder and Arc. */
export const { use: useRootKey } = Flux.createRetrieve<
  RetrieveRootQuery,
  arc.folder.Key
>({
  name: "root folder",
  retrieve: async ({ client }) => (await client.arcs.folders.retrieveRoot()).key,
});

export const { useResult: useResultList } = Flux.createRetrieve<
  arc.folder.RetrieveMultipleParams,
  arc.folder.Folder[]
>({
  name: PLURAL_RESOURCE_NAME,
  ...flux.listReads(({ client, query }) => client.arcs.folders.watch(query)),
});

export type RetrieveAncestorsQuery = { keys: arc.folder.Key[] };

const getCachedAncestry = (
  client: Synnax,
  keys: arc.folder.Key[],
): arc.folder.Folder[] | undefined => {
  const folders = client.arcs.folders.watch(keys).getCached();
  const ancestors = client.arcs.folders.getCachedAncestors(keys);
  if (!query.isLive(folders) || ancestors == null) return undefined;
  return [...folders, ...ancestors];
};

/**
 * Retrieves the folders with the keys and every folder above them, up to the
 * root. A rename or a move of one of them updates the answer.
 */
export const { useResult: useResultAncestors } = Flux.createRetrieve<
  RetrieveAncestorsQuery,
  arc.folder.Folder[]
>({
  name: "folder ancestors",
  retrieve: async ({ client, query: { keys } }) => {
    const [folders, ancestors] = await Promise.all([
      client.arcs.folders.retrieve(keys),
      client.arcs.folders.retrieveAncestors(keys),
    ]);
    return [...folders, ...ancestors];
  },
  onChange: ({ client, query: { keys } }, handler) =>
    client.arcs.folders.onAncestorsChange(keys, () =>
      handler(getCachedAncestry(client, keys)),
    ),
  getCached: ({ client, query: { keys } }) => getCachedAncestry(client, keys),
});

// A batch adds the position of the failed request, which means nothing to the user.
const withoutPosition = (e: unknown): unknown =>
  PathError.matchExact(e) && e.path[0] === "requests" ? e.error : e;

/**
 * Runs a request that changes folders. The Core starts its error text with a lowercase
 * word, so the description of a failure gets a capital. A quoted name at the start
 * keeps its case.
 */
export const describeFailure = async <T>(request: () => Promise<T>): Promise<T> => {
  try {
    return await request();
  } catch (e) {
    const failure = status.fromException(withoutPosition(e), "");
    const description = strings.startSentence(failure.description);
    throw status.toError({ ...failure, description });
  }
};

export interface CreateParams extends arc.folder.CreateParams {}

export const { useUpdate: useCreate } = Flux.createUpdate<CreateParams>({
  name: RESOURCE_NAME,
  verbs: verbs.CREATE,
  update: async ({ data, client }) => {
    const res = await describeFailure(() => client.arcs.folders.create(data));
    return { ...res, parent: data.parent };
  },
});

export interface RenameParams extends Pick<arc.folder.Folder, "key" | "name"> {}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    await describeFailure(() => client.arcs.folders.rename(data.key, data.name));
    return data;
  },
});

export const { useUpdate: useDelete } = Flux.createUpdate<
  arc.folder.Key | arc.folder.Key[]
>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data }) => {
    await describeFailure(() => client.arcs.folders.delete(data));
    return data;
  },
});
