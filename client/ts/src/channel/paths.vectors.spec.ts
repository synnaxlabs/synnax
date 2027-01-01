// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { DataType, id } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it } from "vitest";
import * as z from "zod";

import { createPathFixtures } from "@/channel/testutil";
import { group } from "@/group";
import {
  countRequests,
  createTestClient,
  RECONCILE_RETRY,
  retrievesOf,
  waitForStreamLive,
} from "@/testutil";

const remote = createTestClient();
const { createFolder } = createPathFixtures(remote);

// The vectors pin the path that this client builds to the path that the Core builds.
const VECTORS_URL = new URL(
  "../../../../core/testdata/paths/vectors.json",
  import.meta.url,
);

const vectorsZ = z.object({
  cases: z
    .object({
      name: z.string(),
      folders: z.string().array(),
      channel: z.string(),
      path: z.string(),
    })
    .array(),
});

const { cases } = vectorsZ.parse(JSON.parse(readFileSync(VECTORS_URL, "utf-8")));

type Case = (typeof cases)[number];

/**
 * Makes the folders and the channel of the case, and returns the channel, its path, and
 * the folder that holds it.
 */
const createCase = async ({ folders, channel: name, path }: Case) => {
  // A case with no folders makes its channel at the top.
  const top = folders.length === 0 ? undefined : await createFolder();
  let parent = top;
  for (const folder of folders)
    parent = await remote.groups.create({
      name: folder,
      parent: group.resourceID((parent as group.Group).key),
    });
  const suffix = `_${id.create().toLowerCase()}`;
  const ch = await remote.channels.create({
    name: `${name}${suffix}`,
    dataType: DataType.FLOAT32,
    virtual: true,
    group: parent?.key,
  });
  const prefix = top == null ? "" : `${top.handle}.`;
  return { ch, path: `${prefix}${path}${suffix}`, parent };
};

describe("channel paths shared with the Core", () => {
  beforeAll(async () => await remote.connect());

  it.each(cases)("should build the path of $name as the Core builds it", async (c) => {
    const { ch, path } = await createCase(c);
    // A client that the change stream told of no folder must fetch each one.
    const later = createTestClient();
    await later.connect();
    const res = await later.channels.retrieve({ key: ch.key, includePath: true });
    expect(res.path).toEqual(path);
  });

  it.each(cases)(
    "should look up $name from the cache once the Core answers it",
    { retry: RECONCILE_RETRY },
    async (c) => {
      const { ch, path, parent } = await createCase(c);
      // The change stream told this client of no folder and no channel.
      const local = createTestClient();
      await waitForStreamLive(local.connection);
      const count = await countRequests(local);
      const first = mustAt(await local.channels.lookUp([path]), 0);
      expect(first.key).toEqual(ch.key);
      expect(retrievesOf(count, [ch.key])).toHaveLength(1);
      // The client reads the folders on the path after the Core answers.
      if (parent != null)
        await expect.poll(() => local.groups.getCachedPath(parent.key)).toBeDefined();
      await count.clear();
      const again = mustAt(
        await local.channels.lookUp([path], { includePath: true }),
        0,
      );
      expect(again.key).toEqual(ch.key);
      expect(again.path).toEqual(path);
      expect(retrievesOf(count, [ch.key])).toEqual([]);
    },
  );
});
