// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  group,
  project,
  resource,
  type retention,
} from "@synnaxlabs/client";
import { Channel, Group, Project, Retention } from "@synnaxlabs/pluto";

/** What a rule is for. A null ID is every channel in the Core. */
export interface Target {
  id: resource.ID | null;
  name: string;
}

/** The target of the rule of the whole Core. */
export const ALL_CHANNELS: Target = { id: null, name: "All channels" };

/** A rule with the name of what it is for. */
export interface NamedRule {
  rule: retention.Rule;
  name: string;
}

/** The {@link hash} of the whole Core, which holds everything. */
const CORE = "core";

export const hash = (id?: resource.ID | null): string =>
  id == null ? CORE : resource.idToString(id);

/** A channel that stores data, or a folder or a project that can hold some. */
export interface Node {
  id: resource.ID;
  name: string;
  /** The hash of what holds it. */
  parent: string;
}

/** Everything that a rule can be for, and the rules. */
export interface Tree {
  channels: readonly channel.Channel[];
  /** The channels, the folders, and the projects, by their hash. */
  nodes: ReadonlyMap<string, Node>;
  /** The rules by the hash of what they are for. */
  rules: ReadonlyMap<string, retention.Rule>;
  /** Changes when a node comes, goes, or moves. */
  shape: string;
  /** @returns the first of the node and of what holds it, near to far, that passes. */
  climb: (from: string, test: (id: string) => boolean) => string | undefined;
}

/** Puts one folder of each circle at the top. An old Core could store such folders. */
const cutCircles = (nodes: Map<string, Node>): void =>
  nodes.forEach((node, id) => {
    const passed = new Set<string>();
    let at: string | undefined = node.parent;
    while (at != null && at !== id && !passed.has(at)) {
      passed.add(at);
      at = nodes.get(at)?.parent;
    }
    if (at === id) nodes.set(id, { ...node, parent: CORE });
  });

const createTree = (
  rules: readonly retention.Rule[],
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
  projects: readonly project.Project[],
): Tree => {
  const nodes = new Map<string, Node>();
  const add = (id: resource.ID, name: string, parent?: resource.ID): void => {
    nodes.set(hash(id), { id, name, parent: hash(parent) });
  };
  folders.forEach(({ key, name, parent }) => add(group.resourceID(key), name, parent));
  cutCircles(nodes);
  projects.forEach(({ key, name }) => add(project.resourceID(key), name));
  channels.forEach((ch) => {
    const { key, group: folder, project: owner } = ch;
    let parent: resource.ID | undefined;
    if (folder != null) parent = group.resourceID(folder);
    else if (owner != null) parent = project.resourceID(owner);
    add({ type: "channel", key: key.toString() }, channel.displayName(ch), parent);
  });
  return {
    channels,
    nodes,
    rules: new Map(rules.map((rule) => [hash(rule.target), rule])),
    shape: [...nodes].map(([id, { parent }]) => `${id} ${parent}`).join(),
    climb: (from, test) => {
      let at: string | undefined = from;
      while (at != null && !test(at))
        at = at === CORE ? undefined : (nodes.get(at)?.parent ?? CORE);
      return at;
    },
  };
};

export const nameOf = ({ nodes }: Tree, id: string): string =>
  id === CORE ? ALL_CHANNELS.name : (nodes.get(id)?.name ?? "");

/** The rule that applies to a node. */
export interface AppliedRule extends NamedRule {
  /** Whether the rule is of the node, not of something that holds it. */
  own: boolean;
}

/** @returns the rule that applies: that of the target, or the nearest one above it. */
export const ruleOf = (tree: Tree, id: resource.ID | null): AppliedRule | undefined => {
  const mine = hash(id);
  const at = tree.climb(mine, (at) => tree.rules.has(at));
  if (at == null) return undefined;
  return { rule: tree.rules.get(at)!, name: nameOf(tree, at), own: at === mine };
};

const EVERY_RULE: retention.RetrieveMultipleParams = {};
const STORED: Channel.ListQuery = { where: { virtual: false } };
const FOLDERS: group.RetrieveMultipleParams = { where: { scope: { eq: "channel" } } };
const EVERY_PROJECT: project.RetrieveMultipleParams = {};

export interface TreeResult {
  /** Absent until all of it loads. */
  tree?: Tree;
  error?: Error;
}

/** Reads the channels, what holds them, and the rules, and follows each change. */
export const useTree = (): TreeResult => {
  const rules = Retention.useResultList(EVERY_RULE);
  const channels = Channel.useResultList(STORED);
  const folders = Group.useResultList(FOLDERS);
  const projects = Project.useResultList(EVERY_PROJECT);
  if (rules.variant === "error") return { error: rules.status.details.error };
  if (channels.variant === "error") return { error: channels.status.details.error };
  if (folders.variant === "error") return { error: folders.status.details.error };
  if (projects.variant === "error") return { error: projects.status.details.error };
  if (rules.data == null || channels.data == null) return {};
  if (folders.data == null || projects.data == null) return {};
  return { tree: createTree(rules.data, channels.data, folders.data, projects.data) };
};
