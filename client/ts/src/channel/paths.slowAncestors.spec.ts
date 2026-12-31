// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sleep, TimeSpan } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import type { channel } from "@/channel";
import { createPathFixtures, readsAncestors } from "@/channel/testutil";
import {
  createTestClient,
  delayResponses,
  requestsTo,
  waitForStreamLive,
} from "@/testutil";

const remote = createTestClient();
const { createChannel, createFolder } = createPathFixtures(remote);

/** Longer than the debounce of a refetch and the trip to the Core. */
const SETTLE = TimeSpan.milliseconds(800);

describe("channel paths when the folders above a folder come back late", () => {
  beforeAll(async () => await remote.connect());

  it("should read the folders above a folder once when the folder comes back before them", async () => {
    const outer = await createFolder();
    const inner = await createFolder(outer);
    const ch = await createChannel();
    const client = createTestClient();
    await client.connect();
    const send = delayResponses(
      client,
      (_, req) => readsAncestors(req),
      TimeSpan.milliseconds(300),
    );
    const live = client.channels.watch({
      where: { key: { in: [ch.key] } },
      includePath: true,
    });
    let latest: channel.Channel[] = [];
    onTestFinished(live.onChange((w) => (latest = w?.records ?? [])));
    await live.retrieve();
    await waitForStreamLive(client.connection);
    send.mockClear();
    await remote.batch.send(remote.channels.setGroupRequest(ch.key, inner.key));
    await expect
      .poll(() => latest[0]?.path)
      .toEqual(`${outer.handle}.${inner.handle}.${ch.handle}`);
    await sleep.sleep(SETTLE);
    const reads = requestsTo(send, "/group/retrieve").filter(
      (req) => readsAncestors(req) && JSON.stringify(req).includes(inner.key),
    );
    expect(reads).toHaveLength(1);
  });

  it("should read the folders above a folder once when a read of it and another folder is in flight", async () => {
    const createInner = async () => {
      const outer = await createFolder();
      const inner = await createFolder(outer);
      return { outer, inner };
    };
    const [cached, other] = await Promise.all([createInner(), createInner()]);
    const [a, b] = await Promise.all([0, 1].map(async () => await createChannel()));
    const client = createTestClient();
    await client.connect();
    const send = delayResponses(
      client,
      (_, req) => readsAncestors(req),
      TimeSpan.milliseconds(300),
    );
    // The client holds one folder and not the folder above it.
    await client.groups.retrieve({ key: cached.inner.key });
    const live = client.channels.watch({
      where: { key: { in: [a.key, b.key] } },
      includePath: true,
    });
    let latest: channel.Channel[] = [];
    onTestFinished(live.onChange((w) => (latest = w?.records ?? [])));
    await live.retrieve();
    await waitForStreamLive(client.connection);
    send.mockClear();
    await remote.batch.send([
      ...remote.channels.setGroupRequest(a.key, cached.inner.key),
      ...remote.channels.setGroupRequest(b.key, other.inner.key),
    ]);
    const pathOf = ({ outer, inner }: typeof cached, ch: channel.Channel) =>
      `${outer.handle}.${inner.handle}.${ch.handle}`;
    await expect
      .poll(() => latest.map(({ path }) => path).sort())
      .toEqual([pathOf(cached, a), pathOf(other, b)].sort());
    await sleep.sleep(SETTLE);
    const reads = requestsTo(send, "/group/retrieve").filter(
      (req) => readsAncestors(req) && JSON.stringify(req).includes(other.inner.key),
    );
    expect(reads).toHaveLength(1);
  });
});
