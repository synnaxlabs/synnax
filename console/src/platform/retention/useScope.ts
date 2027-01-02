// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, retention } from "@synnaxlabs/client";

import {
  hash,
  type NamedRule,
  nameOf,
  type Target,
  type Tree,
  useTree,
} from "@/platform/retention/tree";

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

const createScope = (target: Target, tree: Tree): Scope => {
  const { channels, nodes, rules, climb } = tree;
  const mine = hash(target.id);
  const scope: Scope = { channels: [], own: rules.get(mine), inside: [] };
  for (const { key } of channels) {
    const id = hash({ type: "channel", key: key.toString() });
    if (climb(id, (at) => at === mine || rules.has(at)) === mine)
      scope.channels.push(key);
  }
  const above = climb(mine, (at) => at !== mine && rules.has(at));
  if (above != null)
    scope.above = { rule: rules.get(above)!, name: nameOf(tree, above) };
  for (const id of rules.keys()) {
    const node = nodes.get(id);
    // A virtual channel can have a rule, but it holds no data for a rule to delete.
    if (node == null || id === mine) continue;
    if (climb(id, (at) => at === mine) != null) scope.inside.push(node.name);
  }
  return scope;
};

export interface ScopeResult {
  /** Absent until everything around the target loads. */
  scope?: Scope;
  error?: Error;
}

/** Reads what the rule of the target applies to, and follows each change to it. */
export const useScope = (target: Target): ScopeResult => {
  const { tree, error } = useTree();
  return { scope: tree == null ? undefined : createScope(target, tree), error };
};
