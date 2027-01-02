// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group, project } from "@synnaxlabs/client";

/**
 * Finds the project at the top of the chain of groups that holds the group.
 * @param groups - The groups above it, by key. A chain that leaves them ends there.
 * @returns the project, or undefined for a global group.
 */
export const projectOf = (
  { key, parent }: group.Group,
  groups: ReadonlyMap<group.Key, group.Group>,
): project.Key | undefined => {
  const passed = new Set([key]);
  let above = parent;
  while (above?.type === "group" && !passed.has(above.key)) {
    passed.add(above.key);
    above = groups.get(above.key)?.parent;
  }
  return above?.type === "project" ? above.key : undefined;
};
