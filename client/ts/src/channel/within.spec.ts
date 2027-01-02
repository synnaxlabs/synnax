// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { channel } from "@/channel";
import { connectLater, createPathFixtures } from "@/channel/testutil";
import { group } from "@/group";
import type { Synnax } from "@/index";
import { createTestClient, createTestClientWithPolicy } from "@/testutil";

const remote = createTestClient();
const { createFolder, createChannel } = createPathFixtures(remote);

/**
 * Watches the keys of the channels within the groups from a client that connects after
 * the fixtures exist, so no change of a fixture fetches the answer again.
 */
const watchWithin = async (keys: group.Key[]): Promise<() => channel.Key[]> => {
  const later = await connectLater();
  const live = later.channels.watch({ where: { within: keys } });
  let latest: channel.Key[] = [];
  onTestFinished(
    live.onChange((w) => (latest = w?.records.map(({ key }) => key) ?? [])),
  );
  await live.retrieve();
  return () => latest;
};

describe("channel within", () => {
  beforeAll(async () => await remote.connect());

  describe("watch", () => {
    it("should add the channels of a group that another client moves under the group", async () => {
      const [top, moved] = await Promise.all([createFolder(), createFolder()]);
      const ch = await createChannel(moved);
      const keys = await watchWithin([top.key]);
      expect(keys()).toEqual([]);
      await remote.groups.setParent(moved.key, group.resourceID(top.key));
      await expect.poll(keys).toEqual([ch.key]);
    });

    it("should drop the channels of a group that another client moves out of the group", async () => {
      const [top, other] = await Promise.all([createFolder(), createFolder()]);
      const moved = await createFolder(top);
      const ch = await createChannel(moved);
      const keys = await watchWithin([top.key]);
      expect(keys()).toEqual([ch.key]);
      await remote.groups.setParent(moved.key, group.resourceID(other.key));
      await expect.poll(keys).toEqual([]);
    });
  });

  describe("access", () => {
    /**
     * Creates the groups top, hidden under top, and low under hidden, with one channel
     * in each, and a client that can retrieve the channels, top, and low.
     */
    const createHiddenMiddle = async () => {
      const top = await createFolder();
      const hidden = await createFolder(top);
      const low = await createFolder(hidden);
      const [inTop, inHidden, inLow] = await Promise.all([
        createChannel(top),
        createChannel(hidden),
        createChannel(low),
      ]);
      const restricted = await createTestClientWithPolicy(remote, {
        name: "no middle group",
        objects: [
          ...[inTop, inHidden, inLow].map(({ key }) => channel.resourceID(key)),
          group.resourceID(top.key),
          group.resourceID(low.key),
        ],
        actions: ["retrieve"],
      });
      return { top, hidden, low, inTop, inHidden, inLow, restricted };
    };

    /** @returns the keys of the channels within the groups, in ascending order. */
    const keysWithin = async (as: Synnax, keys: group.Key[]): Promise<channel.Key[]> =>
      (await as.channels.retrieve({ where: { within: keys } }))
        .map(({ key }) => key)
        .sort((a, b) => a - b);

    it("should not walk a group that the caller cannot retrieve, as a path does not", async () => {
      const { top, hidden, low, inTop, inLow, restricted } = await createHiddenMiddle();
      const path = `${top.handle}.${hidden.handle}.${low.handle}.${inLow.handle}`;
      expect(
        await restricted.channels.retrieve({ where: { path: { eq: path } } }),
      ).toEqual([]);
      const found = await restricted.channels.retrieve({
        where: { within: [top.key] },
      });
      expect(found.map(({ key }) => key)).toEqual([inTop.key]);
    });

    it("should match the channels within a group whose parent the caller cannot retrieve", async () => {
      const { low, inLow, restricted } = await createHiddenMiddle();
      expect(await keysWithin(restricted, [low.key])).toEqual([inLow.key]);
    });

    it("should match nothing within a group that the caller cannot retrieve", async () => {
      const { hidden, restricted } = await createHiddenMiddle();
      expect(await keysWithin(restricted, [hidden.key])).toEqual([]);
    });

    it("should walk every group for a caller that can retrieve every group", async () => {
      const { top, inTop, inHidden, inLow } = await createHiddenMiddle();
      expect(await keysWithin(remote, [top.key])).toEqual(
        [inTop.key, inHidden.key, inLow.key].sort((a, b) => a - b),
      );
    });
  });
});
