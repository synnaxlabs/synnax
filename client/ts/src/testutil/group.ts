// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { expect } from "vitest";

import type Synnax from "@/client";
import { group } from "@/group";
import type { rack } from "@/rack";
import type { resource } from "@/resource";

interface RackRecords<K> {
  retrieve(params: { key: K }): Promise<{ group?: group.Key }>;
  retrieve(params: {
    where: { groups: group.Key[] } | { rack: { eq: rack.Key }; grouped: false };
  }): Promise<Array<{ key: K }>>;
}

export interface GroupMoveParams<K> {
  client: Synnax;
  /** The rack that holds the record. */
  rack: rack.Key;
  records: RackRecords<NoInfer<K>>;
  key: K;
  id: resource.ID;
}

/**
 * Moves the record into a new group of its rack and back out to the rack. The record
 * shows the group, and retrieval by group and by ungrouped records of the rack agree.
 */
export const expectGroupMove = async <K>({
  client,
  rack,
  records,
  key,
  id,
}: GroupMoveParams<K>): Promise<void> => {
  const rackID = { type: "rack" as const, key: String(rack) };
  const g = await client.groups.create({ name: "Pumps", parent: rackID });
  await client.batch.send(client.groups.moveRequests([id], group.resourceID(g.key)));
  expect((await records.retrieve({ key })).group).toEqual(g.key);
  const grouped = await records.retrieve({ where: { groups: [g.key] } });
  expect(grouped.map((r) => r.key)).toEqual([key]);
  const loose = await records.retrieve({
    where: { rack: { eq: rack }, grouped: false },
  });
  expect(loose.map((r) => r.key)).not.toContain(key);
  await client.batch.send(client.groups.moveRequests([id], rackID));
  expect((await records.retrieve({ key })).group).toBeUndefined();
};
