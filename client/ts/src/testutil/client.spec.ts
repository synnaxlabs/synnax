// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { AuthError, type Synnax } from "@/index";
import {
  CacheReconciledError,
  countRequests,
  createEmptyRole,
  createProxiedTestClient,
  createRequestHold,
  createTestClient,
  createTestUser,
  FAST_RETRY,
  holdRequests,
  newVirtualChannel,
  RECONCILE_RETRY,
  rejectRequests,
  retrievesOf,
  waitForCacheCurrent,
} from "@/testutil";

describe("createTestClient", () => {
  it("should keep the stream denial of a restricted client out of the console", async () => {
    const owner = createTestClient();
    const { key: role } = await createEmptyRole(owner);
    const { username, password } = await createTestUser(owner, { role });
    const client = createTestClient({ username, password });
    await expect.poll(() => client.connection.status.details.streamDenied).toBe(true);
  });

  it("should retry a request without writing to the console", async () => {
    let failures = 0;
    const client = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (failures === 0 && ctx.target.endsWith("/channel/retrieve")) {
            failures++;
            throw new Unreachable({ delivered: false });
          }
          return await next(ctx);
        },
      ],
    });
    const warn = vi.spyOn(console, "warn");
    onTestFinished(() => warn.mockRestore());
    await expect(client.channels.retrieve(["no-such-channel"])).resolves.toEqual([]);
    expect(failures).toBe(1);
    expect(warn).not.toHaveBeenCalled();
  });
});

describe("createTestClient lifetime", () => {
  it("should close a client made inside a test once the test finishes", async () => {
    const made: { client?: Synnax } = {};
    // Finished hooks run in stack order, so this one runs after the client closes.
    onTestFinished(async () => {
      assertDefined(made.client);
      // Closing the client ends its session, so it can no longer sign its requests.
      const err = await made.client.channels
        .retrieve(["no-such-channel"])
        .catch((e: unknown) => e);
      expect(AuthError.matches(err)).toBe(true);
    });
    made.client = createTestClient();
    await made.client.connect();
  });
});

describe("holdRequests", () => {
  it("should send a held request only once released", async () => {
    const sent: string[] = [];
    // A client with a cache fetches the built-in channels each time its change stream
    // goes live, which can happen after connect and send another held request.
    const client = createTestClient({
      cache: false,
      middleware: [
        async (ctx, next) => {
          sent.push(ctx.target);
          return await next(ctx);
        },
      ],
    });
    await client.connect();
    sent.length = 0;
    const { release, sent: held } = holdRequests(client, "/channel/retrieve");
    const retrieving = client.channels.retrieve(["no-such-channel"]);
    const reachedCore = () =>
      sent.some((target) => target.endsWith("/channel/retrieve"));
    await expect.poll(held).toBe(1);
    expect(reachedCore()).toBe(false);
    release();
    await expect(retrieving).resolves.toEqual([]);
    expect(reachedCore()).toBe(true);
  });
});

describe("createRequestHold", () => {
  it("should hold a matching request from engage to release and send the others", async () => {
    const hold = createRequestHold((target) => target.endsWith("/channel/retrieve"));
    const client = createTestClient({ middleware: [hold.middleware] });
    await expect(client.channels.retrieve(["no-such-channel"])).resolves.toEqual([]);
    hold.engage();
    let settled = false;
    const retrieving = client.channels
      .retrieve(["no-such-channel"])
      .finally(() => (settled = true));
    await expect(client.ranges.retrieve({ searchTerm: "rng" })).resolves.toBeDefined();
    expect(settled).toBe(false);
    hold.release();
    await expect(retrieving).resolves.toEqual([]);
  });
});

describe("rejectRequests", () => {
  it("should reject only the requests that match", async () => {
    const client = createTestClient();
    const spy = rejectRequests(
      client,
      (target) => target === "/range/retrieve",
      new Error("boom"),
    );
    onTestFinished(() => spy.mockRestore());
    await expect(client.ranges.retrieve({ searchTerm: "rng" })).rejects.toThrow("boom");
    await expect(client.channels.retrieve(["no-such-channel"])).resolves.toEqual([]);
  });
});

describe("waitForCacheCurrent", () => {
  it("should throw when the client closes first", async () => {
    const client = createTestClient({ cache: false });
    const waiting = expect(waitForCacheCurrent(client)).rejects.toThrow(
      "the client closed before its cache was current",
    );
    await client.close();
    await waiting;
  });
});

describe("countRequests", () => {
  it(
    "should return the requests to a target that the client sent during the count",
    { retry: RECONCILE_RETRY },
    async () => {
      const ch = await newVirtualChannel(createTestClient());
      const client = createTestClient();
      const count = await countRequests(client);
      await client.channels.retrieve(ch.key);
      expect(retrievesOf(count, [ch.key])).toHaveLength(1);
    },
  );

  it("should throw when the change stream reconnects during the count", async () => {
    const ch = await newVirtualChannel(createTestClient());
    const { proxy, client } = await createProxiedTestClient({
      retry: FAST_RETRY,
      onRetry: () => {},
    });
    await client.channels.retrieve(ch.key);
    const count = await countRequests(client);
    await proxy.sever();
    await expect.poll(() => client.connection.status.details.streamLive).toBe(false);
    await proxy.restore();
    await waitForCacheCurrent(client);
    // The reconcile after the reconnect fetched the cached channel.
    expect(() => retrievesOf(count, [ch.key])).toThrow(CacheReconciledError);
  });

  it(
    "should count again from a clear once the cache is current",
    { retry: RECONCILE_RETRY },
    async () => {
      const ch = await newVirtualChannel(createTestClient());
      const { proxy, client } = await createProxiedTestClient({
        retry: FAST_RETRY,
        onRetry: () => {},
      });
      await client.channels.retrieve(ch.key);
      const count = await countRequests(client);
      await proxy.sever();
      await expect.poll(() => client.connection.status.details.streamLive).toBe(false);
      await proxy.restore();
      await count.clear();
      await client.channels.retrieve(ch.key);
      expect(retrievesOf(count, [ch.key])).toEqual([]);
    },
  );

  it(
    "should start after the refetch that a reconnect before it started",
    { retry: RECONCILE_RETRY },
    async () => {
      const { proxy, client } = await createProxiedTestClient({
        retry: FAST_RETRY,
        onRetry: () => {},
      });
      const name = id.create();
      const list = client.channels.watch({ where: { handle: { in: [name] } } });
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      await waitForCacheCurrent(client);
      await proxy.sever();
      await expect.poll(() => client.connection.status.details.streamLive).toBe(false);
      await proxy.restore();
      await waitForCacheCurrent(client);
      const count = await countRequests(client);
      await sleep.sleep(TimeSpan.milliseconds(300));
      const byName = count
        .to("/channel/retrieve")
        .filter((req) => (req as { where?: { name?: unknown } }).where?.name != null);
      expect(byName).toEqual([]);
    },
  );
});

describe("RECONCILE_RETRY", () => {
  let tries = 0;
  it(
    "should run a test again when it throws a CacheReconciledError",
    {
      retry: RECONCILE_RETRY,
    },
    () => {
      tries++;
      if (tries === 1) throw new CacheReconciledError();
      expect(tries).toEqual(2);
    },
  );

  it("should match only the message of a CacheReconciledError", () => {
    expect(RECONCILE_RETRY.condition.test(new CacheReconciledError().message)).toBe(
      true,
    );
    expect(RECONCILE_RETRY.condition.test("expected 1 to equal 0")).toBe(false);
  });
});
