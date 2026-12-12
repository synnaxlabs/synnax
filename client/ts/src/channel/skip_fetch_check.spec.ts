// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, sleep, TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { channel } from "@/channel";
import {
  countRequests,
  createTestClient,
  RECONCILE_RETRY,
  type RequestCount,
} from "@/testutil";

const RETRIEVE = "/channel/retrieve";

/** Returns whether the body of a request names key. */
const names = (req: unknown, key: channel.Key): boolean =>
  new RegExp(`\\b${key}\\b`).test(JSON.stringify(req));

/**
 * Holds each response to a matching request of client that comes between hold() and
 * close(). The client also fetches channels that other clients change, so a hold
 * matches on the request body.
 */
class ResponseHold {
  private holding = false;
  private readonly waiting: Array<() => void> = [];

  constructor(
    client: ReturnType<typeof createTestClient>,
    matches: (target: string, req: unknown) => boolean,
    field: "transport" = "transport",
  ) {
    const { unary } = client[field];
    const send = unary.send.bind(unary);
    vi.spyOn(unary, "send").mockImplementation(async (...args) => {
      const out = await send(...args);
      if (this.holding && matches(args[0], args[1]))
        await new Promise<void>((resolve) => this.waiting.push(resolve));
      return out;
    });
  }

  /** The number of responses held now. */
  get held(): number {
    return this.waiting.length;
  }

  hold(): void {
    this.holding = true;
  }

  /** Stops holding later responses, and keeps the held ones. */
  close(): void {
    this.holding = false;
  }

  /** Releases the oldest held response. */
  releaseNext(): void {
    this.waiting.shift()?.();
  }

  release(): void {
    this.close();
    this.waiting.splice(0).forEach((resolve) => resolve());
  }
}

describe("Check: the fetch after reads that a write kept out", () => {
  let client: ReturnType<typeof createTestClient>;
  let retrieves: ResponseHold;
  let ch: channel.Channel;
  let pending: Array<Promise<unknown>>;

  beforeEach(async () => {
    pending = [];
    client = createTestClient();
    retrieves = new ResponseHold(
      client,
      (target, req) => target === RETRIEVE && names(req, ch.key),
    );
    ch = await client.channels.create({
      name: id.create(),
      virtual: true,
      dataType: DataType.FLOAT32,
    });
    expect(client.channels.store.get(ch.key)).toBeDefined();
  });

  afterEach(async () => {
    retrieves.release();
    // A case that a reconcile voided stops with its reads in flight.
    await Promise.allSettled(pending);
    await client.close();
  });

  const refresh = (): Promise<unknown> => {
    const read = client.channels.store.retrieve([ch.key], { refresh: true });
    pending.push(read);
    return read;
  };

  // A miss or a drop starts a reconcile whose read the hold also holds, so it throws
  // CacheReconciledError when the count is void, and the case runs again.
  const heldIn = (requests: RequestCount): number => {
    requests.to(RETRIEVE);
    return retrieves.held;
  };

  it(
    "Should fetch a channel once after two reads that a write kept out",
    { retry: RECONCILE_RETRY },
    async () => {
      const { store } = client.channels;
      const requests = await countRequests(client);
      const reads = (): unknown[] =>
        requests.to(RETRIEVE).filter((req) => names(req, ch.key));
      retrieves.hold();
      const refreshes = [refresh(), refresh()];
      await expect.poll(() => heldIn(requests)).toBe(1);
      // A write with no seq while nothing is pending, as after a create.
      store.set(ch);
      retrieves.release();
      await Promise.all(refreshes);
      await expect.poll(() => reads().length).toBeGreaterThan(1);
      await sleep.sleep(TimeSpan.milliseconds(300));
      // The held read, then one fetch that starts after the write.
      expect(reads()).toHaveLength(2);
    },
  );

  it(
    "Should fetch a channel once when a kept-out read lands late",
    { retry: RECONCILE_RETRY },
    async () => {
      const { store } = client.channels;
      const requests = await countRequests(client);
      const reads = (): unknown[] =>
        requests.to(RETRIEVE).filter((req) => names(req, ch.key));
      retrieves.hold();
      const first = refresh();
      await expect.poll(() => heldIn(requests)).toBe(1);
      const second = refresh();
      try {
        await expect.poll(() => heldIn(requests)).toBe(2);
        retrieves.close();
        // A write with no seq while nothing is pending, as after a create.
        store.set(ch);
        retrieves.releaseNext();
        await first;
        // The first skip starts a fetch that reads after the write.
        await expect.poll(() => reads().length).toBe(3);
        await sleep.sleep(TimeSpan.milliseconds(300));
        retrieves.releaseNext();
        await second;
        await sleep.sleep(TimeSpan.milliseconds(300));
      } finally {
        retrieves.release();
        await Promise.allSettled([first, second]);
      }
      expect(reads()).toHaveLength(3);
    },
  );

  it(
    "Should repair a channel that a stale write replaced after a read",
    { retry: RECONCILE_RETRY },
    async () => {
      const { store } = client.channels;
      const renamed = `${ch.name}_renamed`;
      await client.channels.rename(ch.key, renamed);
      await expect.poll(() => store.get(ch.key)?.name).toBe(renamed);
      // The entry holds a Core read at the seq of the rename.
      await store.retrieve([ch.key], { refresh: true });
      const requests = await countRequests(client);
      retrieves.hold();
      const read = refresh();
      await expect.poll(() => heldIn(requests)).toBe(1);
      // A write with no seq that lacks the rename, as a late create answer.
      store.set(ch);
      retrieves.release();
      await read;
      // The read was kept out, so a fetch that starts after the write repairs it.
      await expect.poll(() => store.get(ch.key)?.name).toBe(renamed);
      // A reconcile repairs it too, so the repair counts only with no miss or drop.
      requests.to(RETRIEVE);
    },
  );

  it(
    "Should repair a stale write when a frame lands during its fetch",
    { retry: RECONCILE_RETRY },
    async () => {
      const { store } = client.channels;
      const other = createTestClient();
      try {
        const renamed = `${ch.name}_renamed`;
        await client.channels.rename(ch.key, renamed);
        await expect.poll(() => store.get(ch.key)?.name).toBe(renamed);
        await store.retrieve([ch.key], { refresh: true });
        const requests = await countRequests(client);
        retrieves.hold();
        const read = refresh();
        await expect.poll(() => heldIn(requests)).toBe(1);
        // A write with no seq that lacks the rename, as a late create answer.
        store.set(ch);
        retrieves.releaseNext();
        await read;
        // The fetch that the skip starts, answered before the next commit.
        await expect.poll(() => heldIn(requests)).toBe(1);
        retrieves.close();
        // The frame changes only the description of the stale write.
        await other.channels.dispatch(ch.key, {
          type: "set",
          set: { path: ["description"], value: "described", guards: [] },
        });
        await expect.poll(() => store.get(ch.key)?.description).toBe("described");
        retrieves.release();
        await expect.poll(() => store.get(ch.key)?.name).toBe(renamed);
        expect(store.get(ch.key)?.description).toBe("described");
        requests.to(RETRIEVE);
      } finally {
        await other.close();
      }
    },
  );
});
