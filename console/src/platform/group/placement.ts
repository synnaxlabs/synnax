// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group, resource } from "@synnaxlabs/client";

/**
 * Returns the parent that a group write gives a group under the node. A type root, such
 * as every channel, is no parent: its groups sit at the top of their scope.
 */
export const parentFor = (node: resource.ID): resource.ID | undefined =>
  node.key === "" ? undefined : node;

/**
 * Returns where a new group goes when created under the node of a tree. The tree root
 * names the scope by type.
 */
export const placement = (
  node: resource.ID,
  root: resource.ID,
): Pick<group.CreateParams, "parent" | "scope"> => {
  const parent = parentFor(node);
  return { scope: root.type, ...(parent != null && { parent }) };
};
