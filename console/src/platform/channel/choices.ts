// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type group, project, resource } from "@synnaxlabs/client";
import type { Tree } from "@synnaxlabs/lyra/tree";
import { compare, search, Size } from "@synnaxlabs/x";
import pluralize from "pluralize";

interface Named {
  key: string;
  name: string;
  /** The names of its folders and its own name, joined by dots. */
  path: string;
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

export const EMPTY: Branch = {
  key: ROOT,
  name: "All channels",
  path: "",
  branches: [],
  leaves: [],
};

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
  channels.forEach(({ project: key }) => key != null && keys.add(key));
  folders.forEach(({ parent }) => parent?.type === "project" && keys.add(parent.key));
  return project.resourceID([...keys]);
};

/** Drops the folders that hold no channel. */
const prune = (branch: Branch): void => {
  branch.branches.forEach(prune);
  branch.branches = branch.branches.filter(
    ({ branches, leaves }) => branches.length > 0 || leaves.length > 0,
  );
};

/** Puts the channels in the tree of the folders that hold them, in order of name. */
export const build = (
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
  projects: Projects,
): Branch => {
  const root: Branch = { ...EMPTY, branches: [], leaves: [] };
  const all = new Map<group.Key, Branch>(
    folders.map(({ key, name }) => [
      key,
      { key: branchKey(key), name, path: name, branches: [], leaves: [] },
    ]),
  );
  const owners = new Map<Named, resource.ID>();
  folders.forEach(({ key, parent }) => {
    const branch = all.get(key)!;
    const holder = parent?.type === "group" ? all.get(parent.key) : undefined;
    (holder ?? root).branches.push(branch);
    if (parent?.type === "project") owners.set(branch, parent);
  });
  channels.forEach((ch) => {
    const leaf: Leaf = {
      key: leafKey(ch.key),
      channel: ch,
      name: ch.name,
      path: ch.name,
    };
    const holder = ch.group == null ? undefined : all.get(ch.group);
    (holder ?? root).leaves.push(leaf);
    if (ch.project != null) owners.set(leaf, project.resourceID(ch.project));
  });
  prune(root);
  // Two projects can each hold a folder or a channel with the same name.
  const top: Named[] = [...root.branches, ...root.leaves];
  const counts = new Map<string, number>();
  top.forEach(({ name }) => counts.set(name, (counts.get(name) ?? 0) + 1));
  top.forEach((item) => {
    const id = owners.get(item);
    if (id != null && counts.get(item.name)! > 1)
      item.project = projects.get(resource.idToString(id));
  });
  const finish = (branch: Branch, prefix: string): void => {
    branch.branches.sort(NAME_ORDER);
    branch.leaves.sort(NAME_ORDER);
    branch.branches.forEach((b) => {
      b.path = `${prefix}${b.name}`;
      finish(b, `${b.path}.`);
    });
    branch.leaves.forEach((l) => (l.path = `${prefix}${l.name}`));
  };
  finish(root, "");
  return root;
};

export const leavesOf = ({ branches, leaves }: Branch): Leaf[] => [
  ...branches.flatMap(leavesOf),
  ...leaves,
];

/** @returns the channels that the node holds, at any depth. */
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

/** Keeps the leaves that match, and the folders that hold one. */
export const narrow = (branch: Branch, match: (leaf: Leaf) => boolean): Branch => ({
  ...branch,
  branches: branch.branches
    .map((b) => narrow(b, match))
    .filter((b) => b.branches.length > 0 || b.leaves.length > 0),
  leaves: branch.leaves.filter(match),
});

/**
 * Draws a folder that holds only one folder as one line with it, such as "a.b". With
 * leaves, a folder that holds only one channel becomes one line with it too.
 */
export const compact = (branch: Branch, leaves: boolean): Branch => {
  const next: Branch = { ...branch, branches: [], leaves: [...branch.leaves] };
  branch.branches.forEach((b) => {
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
  });
  if (leaves) next.leaves.sort(NAME_ORDER);
  return next;
};

/** @returns whether a path holds every word, where "*" stands for any text. */
const createHolds = (term: string): ((path: string) => boolean) => {
  const tests = term.split(/\s+/).map((word) => {
    if (!word.includes("*")) return (path: string) => path.includes(word);
    const parts = word.split("*").map((p) => p.replace(/[.+?^${}()|[\]\\]/g, "\\$&"));
    const pattern = new RegExp(parts.join(".*"));
    return (path: string) => pattern.test(path);
  });
  return (path) => tests.every((test) => test(path));
};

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
 * Finds the leaves of a search. The words of a term can be in any order. A term of a
 * list first takes the names that it spells whole, and never a name with a typo, so a
 * wrong name in it shows as missing.
 */
export const searchIn = (root: Branch, term: string): Found => {
  const terms = termsOf(term);
  const listed = terms.length > 1;
  const all = leavesOf(root).map(({ key, path }) => ({
    key,
    path: `.${path.toLowerCase()}.`,
  }));
  const leaves = new Set<string>();
  const missing: string[] = [];
  terms.forEach((t) => {
    let hits = listed ? all.filter(({ path }) => path.includes(`.${t}.`)) : [];
    if (hits.length === 0) {
      const holds = createHolds(t);
      hits = all.filter(({ path }) => holds(path));
    }
    if (hits.length === 0 && !listed)
      hits = all.filter(({ path }) => search.matches(path, t));
    if (hits.length === 0) missing.push(t);
    hits.forEach(({ key }) => leaves.add(key));
  });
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
  size: Size;
}

/** @returns the line of the branch and of each branch and leaf in it, by key. */
export const toLines = (
  root: Branch,
  selected: ReadonlySet<channel.Key>,
  sizes?: Sizes,
): Map<string, Line> => {
  const lines = new Map<string, Line>();
  const visit = ({ key, name, project, branches, leaves }: Branch): Line => {
    const line: Line = {
      key,
      name,
      project,
      picked: "none",
      chosen: 0,
      total: 0,
      size: Size.ZERO,
    };
    lines.set(key, line);
    const add = ({ chosen, total, size }: Line): void => {
      line.chosen += chosen;
      line.total += total;
      line.size = line.size.add(size);
    };
    branches.forEach((b) => add(visit(b)));
    leaves.forEach(({ channel, ...rest }) => {
      const on = selected.has(channel.key);
      const leaf: Line = {
        key: rest.key,
        name: rest.name,
        project: rest.project,
        channel,
        picked: on ? "all" : "none",
        chosen: on ? 1 : 0,
        total: 1,
        size: sizes?.get(channel.key) ?? Size.ZERO,
      };
      lines.set(leaf.key, leaf);
      add(leaf);
    });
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
  const sizeOf = ({ key }: Tree.Node): number => lines.get(key)!.size.valueOf();
  if (order === "size") nodes.sort((a, b) => sizeOf(b) - sizeOf(a));
  return nodes;
};

/** @returns the channels of every line under the root. */
export const channelsOf = (root: Branch): channel.Channel[] =>
  leavesOf(root).map(({ channel }) => channel);

/** @returns the channels in the folders, at any depth. */
export const channelsIn = (
  root: Branch,
  folders: readonly group.Key[],
): channel.Channel[] => {
  const keys = new Set(folders.map(branchKey));
  const visit = (branch: Branch): channel.Channel[] =>
    keys.has(branch.key) ? channelsOf(branch) : branch.branches.flatMap(visit);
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
