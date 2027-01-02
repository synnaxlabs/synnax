// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import type { channel } from "@/channel";
import { createPathFixtures } from "@/channel/testutil";
import { group } from "@/group";
import { countRequests, createTestClient, RECONCILE_RETRY } from "@/testutil";

const remote = createTestClient();
const { createChannel, createFolder } = createPathFixtures(remote);

/** Longer than the debounce of a refetch and the trip to the Core. */
const SETTLE = TimeSpan.milliseconds(600);

interface Request {
  where?: { key?: { in?: channel.Key[] } };
  includePath?: boolean;
}

describe("channel paths after one batch makes a folder and moves a channel into it", () => {
  beforeAll(async () => await remote.connect());

  it.each([
    ["at the top", false],
    ["inside another folder", true],
  ])(
    "should not fetch a watched answer again when another client makes a folder %s and moves the channel into it",
    { retry: RECONCILE_RETRY },
    async (_, nested) => {
      const outer = await createFolder();
      const ch = await createChannel(nested ? outer : undefined);
      const client = createTestClient();
      await client.connect();
      const live = client.channels.watch({
        where: { key: { in: [ch.key] } },
        includePath: true,
      });
      let latest: channel.Channel[] = [];
      onTestFinished(live.onChange((w) => (latest = w?.records ?? [])));
      await live.retrieve();
      const count = await countRequests(client);
      const key = crypto.randomUUID();
      const handle = id.create().toLowerCase();
      await remote.batch.send([
        nested
          ? remote.groups.createRequest({
              key,
              handle,
              name: handle,
              parent: group.resourceID(outer.key),
            })
          : remote.groups.createRequest({
              key,
              handle,
              name: handle,
              scope: "channel",
            }),
        ...remote.channels.setGroupRequest(ch.key, key),
      ]);
      const path = nested
        ? `${outer.handle}.${handle}.${ch.handle}`
        : `${handle}.${ch.handle}`;
      await expect.poll(() => latest[0]?.path).toEqual(path);
      await sleep.sleep(SETTLE);
      // The change stream carries the new folder and the move, so the client builds the
      // path with no fetch.
      const refetches = count.to("/channel/retrieve").filter((req) => {
        const { where, includePath } = req as Request;
        return includePath === true && where?.key?.in?.includes(ch.key) === true;
      });
      expect(refetches).toHaveLength(0);
    },
  );
});
