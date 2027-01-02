// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, group, type rack, resource, type Synnax } from "@synnaxlabs/client";
import { Access, Channel, Flux, Group as PGroup, Rack } from "@synnaxlabs/pluto";
import { deep, unique } from "@synnaxlabs/x";

import { TYPES, useNodes } from "@/feature/device/nodes";
import { Device } from "@/platform/device";
import { Group } from "@/platform/group";
import { Tree } from "@/platform/tree";

const rackParent = (r: rack.Rack, root: resource.ID): resource.ID =>
  r.group == null ? root : group.resourceID(r.group);

const groupParent = (g: group.Group): resource.ID =>
  g.parent ?? { type: g.scope, key: "" };

type FoundQuery = { searchTerm: string; limit: number };

const watchFound = (client: Synnax, query: FoundQuery) =>
  client.resources.watch({ ...query, types: TYPES });

const toIDs = ({ records }: { records: resource.Resource[] }): resource.ID[] =>
  records.map(({ id }) => id);

/** Returns the devices of every type that match a term, the best match first. */
const { useResult: useFound } = Flux.createRetrieve<FoundQuery, resource.ID[]>({
  name: "devices",
  equal: deep.equal,
  retrieve: async ({ client, query }) =>
    toIDs(await watchFound(client, query).retrieve()),
  onChange: ({ client, query }, handler) =>
    watchFound(client, query).onChange((found) => handler(found && toIDs(found))),
  getCached: ({ client, query }) => {
    const found = watchFound(client, query).getCached();
    return found && toIDs(found);
  },
});

const useDeviceMatches = (query: FoundQuery | null): Tree.Matches => {
  const found = useFound(query);
  const ids = found.data ?? [];
  const nodes = useNodes(ids.length === 0 ? null : { ids });
  if (ids.length === 0) return Tree.toMatches(found, () => []);
  const matches = Tree.toMatches(nodes, (node) => node);
  if (matches.variant !== "success") return matches;
  const ranks = new Map(ids.map((id, i) => [resource.idToString(id), i]));
  const rankOf = ({ key }: Tree.Hit): number => ranks.get(key) ?? ids.length;
  return {
    ...matches,
    resources: matches.resources.toSorted((a, b) => rankOf(a) - rankOf(b)),
  };
};

/** Returns the channel under each device that a task uses it on. */
const toChannelHits = (ch: channel.Channel): Tree.Hit[] => {
  const devices = (ch.uses ?? [])
    .filter(({ id }) => id.type === "task")
    .flatMap(({ points }) => points)
    .flatMap(({ device }) => device ?? []);
  return unique
    .by(devices, (id) => resource.idToString(id))
    .map((device) => ({ ...Device.placeChannel(device, ch), parent: device }));
};

/** The most resources that the Core returns for one search. */
const MAX_DEVICES = 1000;

const useChannelMatches = (query: FoundQuery | null): Tree.Matches => {
  const canRead = Access.useRetrieveGranted(channel.TYPE_RESOURCE_ID);
  const isAsked = query != null && canRead;
  // The devices keep the limit for the channels that can show: a plot or a calculation
  // also uses channels.
  const all = useFound(isAsked ? { searchTerm: "", limit: MAX_DEVICES } : null);
  const devices = all.data ?? [];
  const found = Channel.useResultMultiple(
    isAsked && devices.length > 0
      ? { ...query, where: { devices }, includeUses: true }
      : null,
  );
  if (!canRead) return { variant: "success", resources: [] };
  if (devices.length === 0) return Tree.toMatches(all, () => []);
  return Tree.toMatches(found, toChannelHits);
};

const useMatches: Tree.UseMatches = (query) => {
  const params = query == null ? null : { searchTerm: query.term, limit: query.limit };
  const groups = Group.useMatches(query);
  const racks = Rack.useResultMultiple(params);
  const devices = useDeviceMatches(params);
  const channels = useChannelMatches(params);
  if (query == null) return [{ variant: "loading" }];
  const { root } = query;
  return [
    ...groups,
    Tree.toMatches(racks, (r) => ({
      ...Tree.toResource("rack")(r.payload),
      parent: rackParent(r, root),
    })),
    devices,
    channels,
  ];
};

/** A node between a match and the root, and the node that holds it. */
interface Folder {
  resource: Tree.Resource;
  parent: resource.ID;
}

const place = (hits: Tree.Hit[], folders: Folder[], root: resource.ID) => {
  const byKey = new Map(folders.map((f) => [f.resource.key, f]));
  const used = new Map<string, Tree.Resource>();
  const paths: Record<string, resource.ID[][]> = {};
  for (const hit of hits) {
    const path: Tree.Resource[] = [];
    let parent: resource.ID | undefined = hit.parent;
    while (parent != null && !resource.idsEqual(parent, root)) {
      const folder = byKey.get(resource.idToString(parent));
      if (folder != null) path.unshift(folder.resource);
      parent = folder?.parent;
    }
    // A match whose folders lead out of the root does not show.
    if (parent == null) continue;
    for (const r of path) used.set(r.key, r);
    paths[hit.key] = [path.map(({ id }) => id)];
  }
  return { resources: [...used.values()], paths };
};

const isDevice = ({ type }: resource.ID): boolean => TYPES.includes(type);

/** Returns the IDs of the devices that hold the nodes, each once. */
const holdersOf = (nodes: Tree.Hit[]): resource.ID[] =>
  unique.by(nodes.map(({ parent }) => parent).filter(isDevice), (id) =>
    resource.idToString(id),
  );

/**
 * Returns the devices that hold the matches, and the chassis and masters that hold
 * those devices.
 */
const useHolders = (matches: Tree.Hit[]): Flux.Result<Tree.Hit[]>[] => {
  const ids = holdersOf(matches);
  const devices = useNodes(ids.length === 0 ? null : { ids });
  const outer = holdersOf(devices.data ?? []);
  const holders = useNodes(outer.length === 0 ? null : { ids: outer });
  return [
    ...(ids.length === 0 ? [] : [devices]),
    ...(outer.length === 0 ? [] : [holders]),
  ];
};

// A group can sit under a rack, and a rack can sit in a group, so the folders above a
// match can alternate between the two. Every rack and group is fetched at once,
// because a cluster has few of them.
const usePlacement: Tree.UsePlacement = (query) => {
  const asked = query != null && query.matches.length > 0;
  const rackResult = Rack.useResultMultiple(asked ? {} : null);
  const groupResult = PGroup.useResultList(asked ? { scope: query.root.type } : null);
  const holders = useHolders(query?.matches ?? []);
  if (query == null) return { variant: "loading" };
  const { matches, root } = query;
  if (!asked) return { variant: "success", placement: place(matches, [], root) };
  for (const result of [rackResult, groupResult, ...holders])
    if (result.variant === "error")
      return { variant: "error", description: result.status.description };
  if (
    rackResult.variant !== "success" ||
    groupResult.variant !== "success" ||
    holders.some(({ variant }) => variant !== "success")
  )
    return { variant: "loading" };
  const folders: Folder[] = [
    ...rackResult.data.map((r) => ({
      resource: Tree.toResource("rack")(r.payload),
      parent: rackParent(r, root),
    })),
    ...groupResult.data.map((g) => ({
      resource: Tree.toResource("group")(g),
      parent: groupParent(g),
    })),
    ...holders
      .flatMap(({ data }) => data ?? [])
      .map(({ parent, ...rest }) => ({ resource: rest, parent })),
  ];
  return { variant: "success", placement: place(matches, folders, root) };
};

/** Searches the device tree: its groups, racks, devices, and the channels on them. */
export const useSearch = Tree.createSearch({
  noun: "devices",
  useMatches,
  usePlacement,
});
