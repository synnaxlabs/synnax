// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { DataType, id, sleep, TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { countRequests, createTestClient } from "@/testutil";

const RETRIEVE = "/channel/retrieve";

/** Holds each response of a target from hold() until release(). */
class ResponseHold {
  readonly middleware: Middleware;
  held = 0;
  private gate: Promise<void> | null = null;
  private open: () => void = () => {};

  constructor(target: RegExp) {
    this.middleware = async (ctx, next) => {
      const out = await next(ctx);
      const { gate } = this;
      if (gate != null && target.test(ctx.target)) {
        this.held++;
        await gate;
      }
      return out;
    };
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

describe("Check: the fetch after reads that a write kept out", () => {
  let client: ReturnType<typeof createTestClient>;
  let retrieves: ResponseHold;
  let ch: channel.Channel;

  beforeEach(async () => {
    retrieves = new ResponseHold(/\/channel\/retrieve(\?|$)/);
    client = createTestClient({ middleware: [retrieves.middleware] });
    ch = await client.channels.create({
      name: id.create(),
      virtual: true,
      dataType: DataType.FLOAT32,
    });
    expect(client.channels.store.get(ch.key)).toBeDefined();
  });

  afterEach(async () => {
    retrieves.release();
    await client.close();
  });

  it("Should fetch a channel once after two reads that a write kept out", async () => {
    const { store } = client.channels;
    const requests = await countRequests(client);
    const reads = (): unknown[] =>
      requests.to(RETRIEVE).filter((req) => JSON.stringify(req).includes(`${ch.key}`));
    retrieves.hold();
    const refreshes = [
      store.retrieve([ch.key], { refresh: true }),
      store.retrieve([ch.key], { refresh: true }),
    ];
    await expect.poll(() => retrieves.held).toBe(1);
    // A write with no seq while nothing is pending, as after a create.
    store.set(ch);
    retrieves.release();
    await Promise.all(refreshes);
    await expect.poll(() => reads().length).toBeGreaterThan(1);
    await sleep.sleep(TimeSpan.milliseconds(300));
    // The held read, then one fetch that starts after the write.
    expect(reads()).toHaveLength(2);
  });
});
