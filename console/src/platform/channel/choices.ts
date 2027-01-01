// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type group, project, resource } from "@synnaxlabs/client";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { compare, map, search, type Size } from "@synnaxlabs/x";
import pluralize from "pluralize";

interface Named {
  key: string;
  name: string;
  /** The names of its folders and its own name, joined by dots. */
  path: string;
  /** The handles of its folders and its own handle, joined by dots. */
  handles: string;
  /** The name of its project, when another project has the same name at its top. */
  project?: string;
}

export interface Leaf extends Named {
  channel: channel.Channel;
}

/** A folder with what it holds. The root holds the top folders. */
export interface Branch extends Named {
  branches: Branch[];
  leaves: Leaf[];
}

export const ROOT = "all";

const leafKey = (key: channel.Key): string => `channel/${key}`;
const branchKey = (key: group.Key): string => `folder/${key}`;

const NAME_ORDER = compare.by<Named, string>(({ name }) => name, compare.natural);

/** The names of projects, by the text of their ID. */
type Projects = ReadonlyMap<string, string>;

/** @returns the IDs of the projects that hold the channels and the folders. */
export const projectIDs = (
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
): resource.ID[] => {
  const keys = new Set<project.Key>();
  for (const { project: key } of channels) if (key != null) keys.add(key);
  for (const { parent } of folders)
    if (parent?.type === "project") keys.add(parent.key);
  return project.resourceID([...keys]);
};

/** Keeps the leaves that match, and the folders that hold one. */
export const narrow = (branch: Branch, match: (leaf: Leaf) => boolean): Branch => ({
  ...branch,
  branches: branch.branches
    .map((b) => narrow(b, match))
    .filter((b) => b.branches.length > 0 || b.leaves.length > 0),
  leaves: branch.leaves.filter(match),
});

/**
 * Puts the channels in the tree of the folders that hold them, in order of name. Leaves
 * out a folder that holds no channel.
 */
export const build = (
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
  projects: Projects,
): Branch => {
  const top: Branch = {
    key: ROOT,
    name: "All channels",
    path: "",
    handles: "",
    branches: [],
    leaves: [],
  };
  const all = new Map<group.Key, Branch>(
    folders.map(({ key, name, handle }) => [
      key,
      {
        key: branchKey(key),
        name,
        path: name,
        handles: handle,
        branches: [],
        leaves: [],
      },
    ]),
  );
  const owners = new Map<string, resource.ID>();
  for (const { key, parent } of folders) {
    const branch = all.get(key)!;
    const holder = parent?.type === "group" ? all.get(parent.key) : undefined;
    (holder ?? top).branches.push(branch);
    if (parent?.type === "project") owners.set(branch.key, parent);
  }
  for (const ch of channels) {
    const name = channel.displayName(ch);
    const leaf: Leaf = {
      key: leafKey(ch.key),
      channel: ch,
      name,
      path: name,
      handles: ch.handle,
    };
    const holder = ch.group == null ? undefined : all.get(ch.group);
    (holder ?? top).leaves.push(leaf);
    if (ch.project != null) owners.set(leaf.key, project.resourceID(ch.project));
  }
  const root = narrow(top, () => true);
  // Two projects can each hold a folder or a channel with the same name.
  const items: Named[] = [...root.branches, ...root.leaves];
  const counts = new Map<string, number>();
  for (const { name } of items) map.increment(counts, name);
  for (const item of items) {
    const id = owners.get(item.key);
    if (id != null && counts.get(item.name)! > 1)
      item.project = projects.get(resource.idToString(id));
  }
  const finish = (branch: Branch, path: string, handles: string): void => {
    const place = (item: Named): void => {
      item.path = `${path}${item.name}`;
      item.handles = `${handles}${item.handles}`;
    };
    branch.branches.sort(NAME_ORDER);
    branch.leaves.sort(NAME_ORDER);
    for (const b of branch.branches) {
      place(b);
      finish(b, `${b.path}.`, `${b.handles}.`);
    }
    for (const l of branch.leaves) place(l);
  };
  finish(root, "", "");
  return root;
};

/** @returns the channels of the folder, at any depth. */
export const leavesOf = ({ branches, leaves }: Branch): Leaf[] => [
  ...branches.flatMap(leavesOf),
  ...leaves,
];

/** @returns the keys of the channels that the node holds, at any depth. */
export const keysOf = (node: Branch | Leaf): channel.Key[] =>
  ("channel" in node ? [node] : leavesOf(node)).map(({ channel: { key } }) => key);

export const branchesOf = ({ branches }: Branch): Branch[] =>
  branches.flatMap((b) => [b, ...branchesOf(b)]);

export const find = (branch: Branch, key: string): Branch | Leaf | undefined => {
  if (branch.key === key) return branch;
  const leaf = branch.leaves.find((l) => l.key === key);
  if (leaf != null) return leaf;
  for (const b of branch.branches) {
    const found = find(b, key);
    if (found != null) return found;
  }
  return undefined;
};

/**
 * Draws a folder that holds only one folder as one line with it, such as "a.b". With
 * leaves, a folder that holds only one channel becomes one line with it too.
 */
export const compact = (branch: Branch, leaves: boolean): Branch => {
  const next: Branch = { ...branch, branches: [], leaves: [...branch.leaves] };
  for (const b of branch.branches) {
    let at = b;
    let { name } = b;
    while (at.leaves.length === 0 && at.branches.length === 1) {
      [at] = at.branches;
      name = `${name}.${at.name}`;
    }
    const drawn = { name, project: b.project };
    if (leaves && at.branches.length === 0 && at.leaves.length === 1) {
      const [leaf] = at.leaves;
      next.leaves.push({ ...leaf, ...drawn, name: `${name}.${leaf.name}` });
    } else next.branches.push(compact({ ...at, ...drawn }, leaves));
  }
  if (leaves) next.leaves.sort(NAME_ORDER);
  return next;
};

/**
 * @returns whether one of the paths of a leaf holds every word, where "*" stands for
 * any text.
 */
const createHolds = (term: string): ((paths: string[]) => boolean) => {
  const tests = term.split(/\s+/).map((word) => {
    if (!word.includes("*")) return (path: string) => path.includes(word);
    const parts = word.split("*").map((p) => p.replace(/[.+?^${}()|[\]\\]/g, "\\$&"));
    const pattern = new RegExp(parts.join(".*"));
    return (path: string) => pattern.test(path);
  });
  return (paths) => paths.some((path) => tests.every((test) => test(path)));
};

const holdsWhole = (paths: string[], term: string): boolean =>
  paths.some((path) => path.includes(`.${term}.`));

/** The terms of a search. A comma makes a list of them. */
const termsOf = (search: string): string[] =>
  search
    .split(",")
    .map((t) => t.trim().toLowerCase())
    .filter((t) => t !== "");

/** @returns whether a search is one plain term, whose words the names show. */
export const isPlain = (term: string): boolean => !/[,*]/.test(term);

export interface Found {
  /** The keys of the leaves that match one of the terms. */
  leaves: ReadonlySet<string>;
  /** The terms of a list that match nothing. */
  missing: string[];
}

/**
 * Finds the leaves of a search, by their names or by their handles. The words of a term
 * can be in any order. A term of a list first takes the names that it spells whole, and
 * never a name with a typo, so a wrong name in it shows as missing.
 */
export const searchIn = (root: Branch, term: string): Found => {
  const terms = termsOf(term);
  const listed = terms.length > 1;
  const all = leavesOf(root).map(({ key, path, handles }) => ({
    key,
    paths: [path, handles].map((p) => `.${p.toLowerCase()}.`),
  }));
  const leaves = new Set<string>();
  const missing: string[] = [];
  for (const t of terms) {
    let hits = listed ? all.filter(({ paths }) => holdsWhole(paths, t)) : [];
    if (hits.length === 0) {
      const holds = createHolds(t);
      hits = all.filter(({ paths }) => holds(paths));
    }
    if (hits.length === 0 && !listed)
      hits = all.filter(({ paths }) => paths.some((p) => search.matches(p, t)));
    if (hits.length === 0) missing.push(t);
    for (const { key } of hits) leaves.add(key);
  }
  return { leaves, missing };
};

export type Sizes = ReadonlyMap<channel.Key, Size>;

/** What one line of the chooser shows. */
export interface Line extends Pick<Named, "key" | "name" | "project"> {
  /** The channel of the line, or undefined on a folder. */
  channel?: channel.Channel;
  picked: "none" | "some" | "all";
  chosen: number;
  total: number;
  /** Absent when it is not known, as for a channel whose data the user cannot read. */
  size?: Size;
}

/** @returns the line of the branch and of each branch and leaf in it, by key. */
export const toLines = (
  root: Branch,
  selected: ReadonlySet<channel.Key>,
  sizes?: Sizes,
): Map<string, Line> => {
  const lines = new Map<string, Line>();
  const visit = ({ key, name, project, branches, leaves }: Branch): Line => {
    const line: Line = { key, name, project, picked: "none", chosen: 0, total: 0 };
    lines.set(key, line);
    const add = ({ chosen, total, size }: Line): void => {
      line.chosen += chosen;
      line.total += total;
      if (size != null) line.size = line.size?.add(size) ?? size;
    };
    for (const b of branches) add(visit(b));
    for (const { channel, ...rest } of leaves) {
      const on = selected.has(channel.key);
      const leaf: Line = {
        key: rest.key,
        name: rest.name,
        project: rest.project,
        channel,
        picked: on ? "all" : "none",
        chosen: on ? 1 : 0,
        total: 1,
        // A calculated channel saves nothing, but it still has data.
        size: channel.calculated ? undefined : sizes?.get(channel.key),
      };
      lines.set(leaf.key, leaf);
      add(leaf);
    }
    if (line.chosen > 0) line.picked = line.chosen === line.total ? "all" : "some";
    return line;
  };
  visit(root);
  return lines;
};

export type Order = "name" | "size";

/** @returns the nodes of the tree, folders first by name, or the largest first. */
export const toNodes = (
  { branches, leaves }: Branch,
  order: Order,
  lines: ReadonlyMap<string, Line>,
): Tree.Node[] => {
  const nodes: Tree.Node[] = [
    ...branches.map((b) => ({ key: b.key, children: toNodes(b, order, lines) })),
    ...leaves.map(({ key }) => ({ key })),
  ];
  const sizeOf = ({ key }: Tree.Node): number => lines.get(key)!.size?.valueOf() ?? -1;
  if (order === "size") nodes.sort((a, b) => sizeOf(b) - sizeOf(a));
  return nodes;
};

/** @returns the keys of the channels in the folders, at any depth. */
export const keysIn = (root: Branch, folders: readonly group.Key[]): channel.Key[] => {
  const keys = new Set(folders.map(branchKey));
  const visit = (branch: Branch): channel.Key[] =>
    keys.has(branch.key) ? keysOf(branch) : branch.branches.flatMap(visit);
  return visit(root);
};

/** Names a selection by its folder or its channel, or else by its count. */
export const nameChoices = (root: Branch, keys: readonly channel.Key[]): string => {
  const selected = new Set(keys);
  const isWhole = (node: Branch | Leaf): boolean => {
    const held = keysOf(node);
    return held.length === selected.size && held.every((key) => selected.has(key));
  };
  if (selected.size === 1) {
    const leaf = leavesOf(root).find(isWhole);
    if (leaf != null) return leaf.path;
  }
  const folder = branchesOf(root).find(isWhole);
  if (folder != null) return folder.path;
  return isWhole(root) ? root.name : pluralize("channel", keys.length, true);
};
