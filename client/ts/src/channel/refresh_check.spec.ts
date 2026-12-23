// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { channel } from "@/channel";
import {
  countRequests,
  countWrites,
  createTestClient,
  FrameHold,
  RECONCILE_RETRY,
  type RequestCount,
  waitForCacheCurrent,
} from "@/testutil";

const RETRIEVE = "/channel/retrieve";

/** Returns whether the body of a request names key. */
const names = (req: unknown, key: channel.Key): boolean =>
  new RegExp(`\\b${key}\\b`).test(JSON.stringify(req));

/**
 * Holds each response to a matching request of client from hold() until release(). The
 * client also fetches channels that other clients change, so a hold matches on the
 * request body.
 */
class ResponseHold {
  held = 0;
  private gate: Promise<void> | null = null;
  private open: () => void = () => {};

  constructor(
    client: ReturnType<typeof createTestClient>,
    matches: (target: string, req: unknown) => boolean,
    field: "transport" = "transport",
  ) {
    const { unary } = client[field];
    const send = unary.send.bind(unary);
    vi.spyOn(unary, "send").mockImplementation(async (...args) => {
      const out = await send(...args);
      const { gate } = this;
      if (gate != null && matches(args[0], args[1])) {
        this.held++;
        await gate;
      }
      return out;
    });
  }

  hold(): void {
    this.gate = new Promise((resolve) => {
      this.open = resolve;
    });
  }

  release(): void {
    this.gate = null;
    this.open();
  }
}

describe("Check: a refresh read and an older echo", () => {
  let client: ReturnType<typeof createTestClient>;
  let other: ReturnType<typeof createTestClient>;
  let frames: FrameHold;
  let retrieves: ResponseHold;
  let ch: channel.Channel;

  beforeEach(async () => {
    frames = new FrameHold();
    client = createTestClient();
    retrieves = new ResponseHold(
      client,
      (target, req) => target === RETRIEVE && names(req, ch.key),
    );
    const open = client.openStreamer.bind(client);
    client.openStreamer = async (config) => frames.wrap(await open(config));
    other = createTestClient();
    ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.retrieve(ch.key);
    await waitForCacheCurrent(client);
    expect(frames.opened).toBe(true);
  });

  afterEach(async () => {
    frames.releaseAll();
    retrieves.release();
    await other.close();
    await client.close();
  });

  // Wraps read to throw CacheReconciledError first when a miss or a drop voided the
  // count. A miss can drop the older echo, and its reconcile reads the newer name.
  const counted =
    <T>(requests: RequestCount, read: () => T) =>
    (): T => {
      requests.to(RETRIEVE);
      return read();
    };

  // Refreshes the channel, and applies the echo that holds the older name while the
  // read is in flight. The Core answers the read after the newer rename.
  const refreshAround = async (
    requests: RequestCount,
    older: string,
  ): Promise<void> => {
    const { store } = client.channels;
    retrieves.hold();
    const refresh = store.retrieve([ch.key], { refresh: true });
    try {
      await expect.poll(counted(requests, () => retrieves.held)).toBe(1);
      const writes = countWrites(store, ch.key);
      await expect
        .poll(counted(requests, () => frames.releaseThrough(older)))
        .toBe(true);
      await expect.poll(counted(requests, () => writes.count())).toBeGreaterThan(0);
      writes.release();
      requests.to(RETRIEVE);
      expect(store.get(ch.key)?.name).toEqual(older);
    } finally {
      retrieves.release();
      await refresh;
    }
  };

  it(
    "Should cache the newer name when an own older echo comes mid-read",
    { retry: RECONCILE_RETRY },
    async () => {
      const older = id.create();
      const newer = id.create();
      const requests = await countRequests(client);
      frames.hold();
      await client.channels.dispatch(ch.key, channel.rename({ name: older }));
      await other.channels.dispatch(ch.key, channel.rename({ name: newer }));
      await refreshAround(requests, older);
      expect((await other.channels.retrieve(ch.key)).name).toEqual(newer);
      requests.to(RETRIEVE);
      expect(client.channels.store.get(ch.key)?.name).toEqual(newer);
    },
  );

  it(
    "Should cache the newer name when another older echo comes mid-read",
    { retry: RECONCILE_RETRY },
    async () => {
      const older = id.create();
      const newer = id.create();
      const requests = await countRequests(client);
      frames.hold();
      await other.channels.dispatch(ch.key, channel.rename({ name: older }));
      await other.channels.dispatch(ch.key, channel.rename({ name: newer }));
      await refreshAround(requests, older);
      expect((await other.channels.retrieve(ch.key)).name).toEqual(newer);
      requests.to(RETRIEVE);
      expect(client.channels.store.get(ch.key)?.name).toEqual(newer);
    },
  );
});
