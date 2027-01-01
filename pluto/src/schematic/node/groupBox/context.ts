// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Store } from "@synnaxlabs/lyra/store";

/** Parents gives each grouped node the key of the group box that holds it. */
export const Parents = Store.createEntries<string>("GroupBox.Parents");

/** Locked holds the keys of the locked nodes. A click on the padlock of a group box
 * calls its onItem with the key of the box. */
export const Locked = Store.createMembership("GroupBox.Locked");

/** Held holds the keys of the nodes that a person drags. */
export const Held = Store.createMembership("GroupBox.Held");

/** Seen gives each group that fits its parts whether it draws something of its own. It
 * has no entry for a container, which keeps the size of its wall. */
export const Seen = Store.createEntries<boolean>("GroupBox.Seen");

/** useMembers returns the keys of the nodes that the group box holds. */
export const useMembers = (key: string): string[] =>
  [...Parents.useEntries()].flatMap(([k, parent]) => (parent === key ? [k] : []));

/** ancestorsOf returns the group boxes that hold the key, innermost first. */
export const ancestorsOf = (
  key: string,
  parentOf: ReadonlyMap<string, string>,
): string[] => {
  const ancestors: string[] = [];
  let parent = parentOf.get(key);
  // Edits apply before the Core refuses a loop of parents, so a loop can exist briefly.
  while (parent != null && ancestors.length <= parentOf.size) {
    ancestors.push(parent);
    parent = parentOf.get(parent);
  }
  return ancestors;
};

/** seenIn returns the keys of the nodes that a person sees as the parts of a group: its
 * own, and in place of a group that draws nothing, the parts of that one. */
export const seenIn = (
  group: string,
  parentOf: ReadonlyMap<string, string>,
  seen: ReadonlyMap<string, boolean>,
): string[] => {
  const isUnseen = (key: string): boolean => seen.get(key) === false;
  return [...parentOf.keys()].filter((key) => {
    if (isUnseen(key)) return false;
    const around = ancestorsOf(key, parentOf);
    const depth = around.indexOf(group);
    return depth >= 0 && around.slice(0, depth).every(isUnseen);
  });
};

/** depthOf returns how many group boxes hold the key, one inside the next. */
export const depthOf = (key: string, parentOf: ReadonlyMap<string, string>): number =>
  ancestorsOf(key, parentOf).length;

/** useDepth returns how many group boxes hold the node, one inside the next. */
export const useDepth = (key: string): number =>
  Parents.useSelect((parentOf) => depthOf(key, parentOf));
