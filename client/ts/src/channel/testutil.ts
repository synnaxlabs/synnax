// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { onTestFinished } from "vitest";

import type { policy } from "@/access/policy";
import type { role } from "@/access/role";
import type { channel } from "@/channel";
import { group } from "@/group";
import type { Synnax } from "@/index";
import type { resource } from "@/resource";
import { createTestClient } from "@/testutil";

/** Returns helpers that create folders of channels and channels through the client. */
export const createPathFixtures = (client: Synnax) => ({
  /** Creates a folder of channels, inside parent when given. */
  createFolder: async (parent?: group.Group): Promise<group.Group> =>
    await client.groups.create(
      parent == null
        ? { name: id.create(), scope: "channel" }
        : { name: id.create(), parent: group.resourceID(parent.key) },
    ),
  /** Creates a virtual float32 channel, inside folder when given. */
  createChannel: async (folder?: group.Group): Promise<channel.Channel> =>
    await client.channels.create({
      name: `path_${id.create()}`,
      dataType: DataType.FLOAT32,
      virtual: true,
      group: folder?.key,
    }),
});

/**
 * Returns a policy that lets the role retrieve the objects. An id after its name keeps
 * the name unique.
 */
export const createRetrievePolicy = (
  r: role.Role,
  name: string,
  objects: resource.ID[],
): policy.New => ({
  name: `${name} ${id.create()}`,
  role: r.key,
  objects,
  actions: ["retrieve"],
});

/** Returns whether a request reads the folders above a folder. */
export const readsAncestors = (req: unknown): boolean =>
  (req as group.RetrieveRequest).where?.ancestorsOf != null;

/**
 * Connects a client that the change stream told of no folder made before, so it must
 * fetch the folders on each path. The client closes when the test finishes.
 */
export const connectLater = async (): Promise<Synnax> => {
  const later = createTestClient();
  onTestFinished(async () => await later.close());
  await later.connect();
  return later;
};
