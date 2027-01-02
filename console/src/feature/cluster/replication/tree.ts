// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type group, type project, resource } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";

import { Channel } from "@/platform/channel";

/** A project, a folder, or a channel of one Core. */
export interface Item {
  /** The text of the ID, made once, as each click looks up each item. */
  key: string;
  id: resource.ID;
  name: string;
  items: Item[];
  /** What the chooser shows of a channel. Absent for a project and a folder. */
  channel?: Channel.Choosable;
}

const ORDER = compare.by<Item, string>(({ name }) => name, compare.natural);

/** @returns the item with a key, at any depth. */
export const findItem = (items: readonly Item[], key: string): Item | undefined => {
  for (const item of items) {
    const found = item.key === key ? item : findItem(item.items, key);
    if (found != null) return found;
  }
  return undefined;
};

/** What one Core holds: its projects, and what is in none of them. */
export interface Contents {
  channels: readonly (Channel.Choosable &
    Pick<channel.Channel, "name" | "group" | "project">)[];
  folders: readonly Pick<group.Group, "key" | "name" | "parent">[];
  projects: readonly Pick<project.Project, "key" | "name">[];
}

/** @returns the tree of what one Core holds, in order of name. Keeps empty folders. */
export const createTree = ({ channels, folders, projects }: Contents): Item[] => {
  const top: Item[] = [];
  const all = new Map<string, Item>();
  const create = (id: resource.ID, name: string): Item => {
    const key = resource.idToString(id);
    const item: Item = { key, id, name, items: [] };
    all.set(key, item);
    return item;
  };
  const put = (item: Item, parent?: resource.ID): void => {
    const holder = parent == null ? undefined : all.get(resource.idToString(parent));
    (holder?.items ?? top).push(item);
  };
  projects.forEach(({ key, name }) => put(create({ type: "project", key }, name)));
  const made = folders.map(({ key, name, parent }) => ({
    item: create({ type: "group", key }, name),
    parent,
  }));
  made.forEach(({ item, parent }) => put(item, parent));
  channels.forEach((channel) => {
    const { key, name, group, project } = channel;
    const item = create({ type: "channel", key: String(key) }, name);
    item.channel = channel;
    if (group != null) put(item, { type: "group", key: group });
    else put(item, project == null ? undefined : { type: "project", key: project });
  });
  all.forEach(({ items }) => items.sort(ORDER));
  return top.sort(ORDER);
};

/** One line of the trees of several Cores, for what has the same kind and path. */
export interface Shared {
  /** The kind and the path, which no other line has. */
  key: string;
  name: string;
  type: resource.ID["type"];
  /** The item of each Core that has it, by the key of the Core. */
  on: Map<string, Item>;
  items: Shared[];
}

/** Puts the trees of several Cores together by kind and name at each level. */
export const mergeTrees = (trees: ReadonlyMap<string, readonly Item[]>): Shared[] => {
  const top: Shared[] = [];
  const all = new Map<string, Shared>();
  const add = (core: string, items: readonly Item[], into: Shared[], above: string) =>
    items.forEach((item) => {
      const { id, name, items: inner } = item;
      // A name can hold any character, so JSON keeps two paths apart.
      let key = `${above}${JSON.stringify([id.type, name])}`;
      // Two projects of one Core can have one name. Each keeps its own line.
      for (let i = 2; all.get(key)?.on.has(core) === true; i++)
        key = `${above}${JSON.stringify([id.type, name, i])}`;
      let shared = all.get(key);
      if (shared == null) {
        shared = { key, name, type: id.type, on: new Map(), items: [] };
        all.set(key, shared);
        into.push(shared);
      }
      shared.on.set(core, item);
      add(core, inner, shared.items, key);
    });
  trees.forEach((items, core) => add(core, items, top, ""));
  const order = compare.by<Shared, string>(({ name }) => name, compare.natural);
  all.forEach(({ items }) => items.sort(order));
  return top.sort(order);
};

/** The lines of several Cores as the chooser takes them. */
export interface Choices {
  root: Channel.Branch;
  /** The numbers that stand for the channels, by the key of the line. */
  numbers: ReadonlyMap<string, channel.Key>;
  lines: ReadonlyMap<string, Shared>;
}

/**
 * @returns the lines for the chooser. Two Cores can give two channels one key, so a
 * number that only the chooser sees stands for each.
 */
export const createChoices = (top: readonly Shared[]): Choices => {
  const numbers = new Map<string, channel.Key>();
  const lines = new Map<string, Shared>();
  const fill = (
    branch: Channel.Branch,
    items: readonly Shared[],
    prefix: string,
  ): Channel.Branch => {
    items.forEach((line) => {
      const { key, name, on, items: inner } = line;
      const path = `${prefix}${name}`;
      lines.set(key, line);
      const [{ channel }] = on.values();
      if (channel == null) {
        const next = fill(
          { key, name, path, branches: [], leaves: [] },
          inner,
          `${path}.`,
        );
        if (next.branches.length > 0 || next.leaves.length > 0)
          branch.branches.push(next);
        return;
      }
      const number = numbers.size + 1;
      numbers.set(key, number);
      const { dataType, calculated, payload } = channel;
      const shown = { key: number, dataType, calculated, payload };
      branch.leaves.push({ key, name, path, channel: shown });
    });
    return branch;
  };
  const root = { key: Channel.ROOT, name: "All channels", path: "" };
  return { root: fill({ ...root, branches: [], leaves: [] }, top, ""), numbers, lines };
};
