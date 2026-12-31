// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type group, project, type resource, type Synnax } from "@synnaxlabs/client";

import type { Tree } from "@/platform/tree";

/**
 * Returns the parent that a group write gives a group under the node. A type root, such
 * as every channel, is no parent: its groups sit at the top of their scope.
 */
export const parentFor = (node: resource.ID): resource.ID | undefined =>
  node.key === "" ? undefined : node;

/**
 * Returns where a new group goes when created under the node of a tree. The tree root
 * names the scope by type. A group at the top of a tier that is a project sits in that
 * project.
 */
export const placement = (
  node: resource.ID,
  root: resource.ID,
  tier?: Tree.Tier,
): Pick<group.CreateParams, "parent" | "scope"> => {
  const top = tier == null ? undefined : project.resourceID(tier);
  const parent = parentFor(node) ?? top;
  return { scope: root.type, ...(parent != null && { parent }) };
};

/** Returns the tier of a channel or a channel group that sits at the top of it. */
export const retrieveTier = async (
  client: Synnax,
  { type, key }: resource.ID,
): Promise<Tree.Tier> => {
  if (type === "channel")
    return (await client.channels.retrieve(Number(key))).project ?? null;
  const { parent } = await client.groups.retrieve({ key });
  return parent?.type === "project" ? parent.key : null;
};
