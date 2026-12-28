// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type group,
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

/** What the rule of a target would apply to, and the rules around it. */
export interface Scope {
  /** The channels that store data and whose nearest rule is that of the target. */
  channels: channel.Key[];
  own?: retention.Rule;
  /** The rule that applies when the target has no rule of its own. */
  above?: NamedRule;
  /** The names of the folders, channels, and projects inside that have a rule. */
  inside: string[];
}

const CORE = "core";

const hash = (id?: resource.ID | null): string =>
  id == null ? CORE : resource.idToString(id);

const createScope = (
  target: Target,
  rules: readonly retention.Rule[],
  channels: readonly channel.Channel[],
  folders: readonly group.Group[],
  projects: readonly project.Project[],
): Scope => {
  const parents = new Map<string, string>();
  const names = new Map([[CORE, ALL_CHANNELS.name]]);
  projects.forEach(({ key, name }) => names.set(hash(project.resourceID(key)), name));
  folders.forEach(({ key, name, parent }) => {
    const id = hash({ type: "group", key });
    names.set(id, name);
    parents.set(id, hash(parent));
  });
  channels.forEach((ch) => {
    const id = hash({ type: "channel", key: ch.key.toString() });
    names.set(id, ch.name);
    let parent = CORE;
    if (ch.group != null) parent = hash({ type: "group", key: ch.group });
    else if (ch.project != null) parent = hash(project.resourceID(ch.project));
    parents.set(id, parent);
  });
  const mine = hash(target.id);
  const byTarget = new Map(rules.map((rule) => [hash(rule.target), rule]));
  /** @returns the first of the item and of what holds it, near to far, that passes. */
  const climb = (from: string, test: (id: string) => boolean): string | undefined => {
    // An old Core could store folders that hold each other. The rule of the whole Core
    // is then the next one up.
    const passed = new Set<string>();
    let at = from;
    while (!test(at)) {
      if (at === CORE) return undefined;
      passed.add(at);
      const next = parents.get(at) ?? CORE;
      at = passed.has(next) ? CORE : next;
    }
    return at;
  };
  const scope: Scope = { channels: [], own: byTarget.get(mine), inside: [] };
  channels.forEach(({ key }) => {
    const id = hash({ type: "channel", key: key.toString() });
    if (climb(id, (at) => at === mine || byTarget.has(at)) === mine)
      scope.channels.push(key);
  });
  const above = climb(mine, (at) => at !== mine && byTarget.has(at));
  if (above != null)
    scope.above = { rule: byTarget.get(above)!, name: names.get(above) ?? "" };
  byTarget.forEach((_, id) => {
    const name = names.get(id);
    // A virtual channel can have a rule, but it holds no data for a rule to delete.
    if (name == null || id === mine) return;
    if (climb(id, (at) => at === mine) != null) scope.inside.push(name);
  });
  return scope;
};

const EVERY_RULE: retention.RetrieveMultipleParams = {};
const STORED: Channel.ListQuery = { where: { virtual: false } };
const FOLDERS: group.RetrieveMultipleParams = { where: { scope: { eq: "channel" } } };
const EVERY_PROJECT: project.RetrieveMultipleParams = {};

export interface ScopeResult {
  /** Absent until everything around the target loads. */
  scope?: Scope;
  error?: Error;
}

/** Reads what the rule of the target applies to, and follows each change to it. */
export const useScope = (target: Target): ScopeResult => {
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
  return {
    scope: createScope(target, rules.data, channels.data, folders.data, projects.data),
  };
};
