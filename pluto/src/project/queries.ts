// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  actions,
  type group,
  project,
  query,
  type resource,
  type Synnax,
  UnexpectedError,
} from "@synnaxlabs/client";
import { array, deep, record, verbs } from "@synnaxlabs/x";
import type { z } from "zod";

import { Flux } from "@/flux";

const RESOURCE_NAME = "project";
const PLURAL_RESOURCE_NAME = "projects";

export type RetrieveQuery = {
  key: project.Key;
};

export const { use, useResult } = Flux.createRetrieve<RetrieveQuery, project.Project>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query }) => await client.projects.retrieve(query),
  onChange: ({ client, query }, handler) =>
    client.projects.watch(query).onChange(handler),
  getCached: ({ client, query }) => client.projects.watch(query).getCached(),
});

export type RetrieveMultipleQuery = {
  keys: project.Key[];
};

export const { use: useMultiple, useResult: useResultMultiple } = Flux.createRetrieve<
  RetrieveMultipleQuery,
  project.Project[]
>({
  name: PLURAL_RESOURCE_NAME,
  retrieve: async ({ client, query: { keys } }) => await client.projects.retrieve(keys),
  onChange: ({ client, query: { keys } }, handler) =>
    client.projects.watch(keys).onChange(handler),
  getCached: ({ client, query: { keys } }) => client.projects.watch(keys).getCached(),
});

export type DeleteParams = project.Key | project.Key[];

export const { useUpdate: useDelete } = Flux.createUpdate<DeleteParams>({
  name: RESOURCE_NAME,
  verbs: verbs.DELETE,
  update: async ({ client, data, onOptimisticComplete }) => {
    const keys = array.toArray(data);
    await client.projects.delete(keys, {
      onOptimistic: async () => await onOptimisticComplete(data),
    });
    return data;
  },
});

export interface RenameParams {
  key: project.Key;
  name: string;
}

export const { useUpdate: useRename } = Flux.createUpdate<RenameParams>({
  name: RESOURCE_NAME,
  verbs: verbs.RENAME,
  update: async ({ client, data }) => {
    const { key, name } = data;
    await client.projects.rename(key, name);
    return data;
  },
});

export const formSchema = project.projectZ.partial({ key: true });

export const formPath = deep.path<z.infer<typeof formSchema>>();

const INITIAL_VALUES: z.infer<typeof formSchema> = {
  name: "",
};

export const useForm = Flux.createForm<RetrieveQuery, typeof formSchema>({
  name: RESOURCE_NAME,
  schema: formSchema,
  initialValues: INITIAL_VALUES,
  retrieve: async ({ client, query: { key } }) => await client.projects.retrieve(key),
  getCached: ({ client, query: { key } }) => {
    const cached = client.projects.watch(key).getCached();
    return query.isLive(cached) ? cached : undefined;
  },
  update: async ({ client, value, set, stored }) => {
    const values = value();
    if (values.key == null) {
      const created = await client.projects.create(values);
      set(formPath.key, created.key);
      return;
    }
    const edits = actions.diffFields(formSchema, stored, values, ["name"]);
    if (edits.length > 0) await client.projects.dispatch(values.key, edits);
  },
});

/** A record type that sits in the groups of a project. A panel shows these. */
export type VisualizationType = "schematic" | "lineplot" | "log" | "table" | "video";

/** A record type that belongs to a project. */
export type MemberType = VisualizationType | "panel";

/** A record of any member type. */
export interface Member extends record.KeyedNamed<string>, project.Member {}

/** The flat where fields that every member client takes. */
export interface MemberQuery {
  key?: string[];
  projects?: project.Key[];
}

/** The calls that every member client answers. */
export interface MemberClient {
  retrieve(query: MemberQuery): Promise<Member[]>;
  watch(
    query: MemberQuery & { order?: { field: "name" } },
  ): query.list.List<Member, unknown>;
  readonly setProjectRequest: project.MoveRequest<string>;
}

/** A record of any visualization type. */
export interface Visualization extends record.KeyedNamed<string>, project.Movable {}

/** The flat where fields that every visualization client takes. */
export interface VisualizationQuery extends MemberQuery {
  groups?: group.Key[];
  grouped?: boolean;
}

/** The calls that every visualization client answers. */
export interface VisualizationClient {
  retrieve(query: VisualizationQuery): Promise<Visualization[]>;
  watch(
    query: VisualizationQuery & { order?: { field: "name" } },
  ): query.list.List<Visualization, unknown>;
  readonly setProjectRequest: project.MoveRequest<string>;
}

/** Returns the client of each visualization type. */
export const VISUALIZATIONS: Record<
  VisualizationType,
  (client: Synnax) => VisualizationClient
> = {
  schematic: (client) => client.schematics,
  lineplot: (client) => client.lineplots,
  log: (client) => client.logs,
  table: (client) => client.tables,
  video: (client) => client.videos,
};

export const VISUALIZATION_TYPES = record.keys(VISUALIZATIONS);

export const isVisualizationType = (type: resource.Type): type is VisualizationType =>
  type in VISUALIZATIONS;

/** Returns the client of each member type. */
export const MEMBERS: Record<MemberType, (client: Synnax) => MemberClient> = {
  ...VISUALIZATIONS,
  panel: (client) => client.panels,
};

const isMemberType = (type: resource.Type): type is MemberType => type in MEMBERS;

export type RetrieveSiblingsQuery = {
  resourceID?: resource.ID;
  types: MemberType[];
};

export interface Sibling extends record.KeyedNamed<string> {
  type: MemberType;
}

/**
 * Retrieves the members of the given types that share the queried member's project,
 * excluding the member itself. Returns an empty list when the member belongs to no
 * project.
 * @throws if the resource is not a member of a project.
 */
export const retrieveSiblings = async (
  client: Synnax,
  { resourceID, types }: RetrieveSiblingsQuery,
): Promise<Sibling[]> => {
  if (resourceID == null) return [];
  if (!isMemberType(resourceID.type))
    throw new UnexpectedError(`a ${resourceID.type} does not belong to a project`);
  const [source] = await MEMBERS[resourceID.type](client).retrieve({
    key: [resourceID.key],
  });
  if (source?.project == null) return [];
  const projects = [source.project];
  const siblings = await Promise.all(
    types.map(async (type) =>
      (await MEMBERS[type](client).retrieve({ projects })).map(({ key, name }) => ({
        key,
        name,
        type,
      })),
    ),
  );
  return siblings.flat().filter(({ key }) => key !== resourceID.key);
};

/** How many visualizations of each type a project holds. */
export type Contents = Record<VisualizationType, number>;

type ContentWindow = query.list.Window<Visualization, unknown>;

const contentLists = (client: Synnax, key: project.Key) =>
  VISUALIZATION_TYPES.map((type) =>
    VISUALIZATIONS[type](client).watch({ projects: [key] }),
  );

const count = (windows: ContentWindow[]): Contents =>
  Object.fromEntries(
    VISUALIZATION_TYPES.map((type, i) => [type, windows[i].records.length]),
  ) as Contents;

// Undefined until every list holds a window, so a partial count never shows.
const countCached = (
  lists: query.list.List<Visualization, unknown>[],
): Contents | undefined => {
  const windows: ContentWindow[] = [];
  for (const list of lists) {
    const window = list.getCached();
    if (window == null) return undefined;
    windows.push(window);
  }
  return count(windows);
};

/**
 * Counts the visualizations of each type in a project, kept current as they are
 * created, moved, and deleted.
 */
export const { useResult: useResultContents } = Flux.createRetrieve<
  RetrieveQuery,
  Contents
>({
  name: RESOURCE_NAME,
  retrieve: async ({ client, query: { key } }) =>
    count(
      await Promise.all(
        contentLists(client, key).map(async (list) => await list.retrieve()),
      ),
    ),
  onChange: ({ client, query: { key } }, handler) => {
    const lists = contentLists(client, key);
    const stops = lists.map((list) => list.onChange(() => handler(countCached(lists))));
    return () => stops.forEach((stop) => stop());
  },
  getCached: ({ client, query: { key } }) => countCached(contentLists(client, key)),
  equal: (prev, next) => VISUALIZATION_TYPES.every((type) => prev[type] === next[type]),
});
