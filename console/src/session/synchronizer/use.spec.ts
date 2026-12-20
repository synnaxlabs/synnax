// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type connection, label, type Synnax as Client } from "@synnaxlabs/client";
import {
  createProxiedTestClient,
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { type breaker, scheduler, sleep, TimeSpan } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Synchronizer } from "@/session/synchronizer";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

// The reconnect spec expects retries while its proxy is severed.
const quiet = (): void => {};

/**
 * Creates two entries that log to calls: the first waits on gate between its start and
 * its end, and the second logs once.
 */
const createGatedEntries = (calls: string[], gate: Promise<void>) => [
  {
    name: "first",
    use: () => ({
      reconcile: async () => {
        calls.push("first:start");
        await gate;
        calls.push("first:end");
      },
    }),
  },
  {
    name: "second",
    use: () => ({
      reconcile: () => {
        calls.push("second");
      },
    }),
  },
];

// Waits for the first check to name the cluster. A hook that renders before it sees
// an extra pass once the key arrives.
const waitForClusterKey = async (client: Client): Promise<void> => {
  await expect
    .poll(() => client.connection.status.details.clusterKey !== "")
    .toBe(true);
};

// Renders a synchronizer with one listener, and waits for it to listen. ended reads
// whether the listener ended.
const renderListener = async (client: Client) => {
  let ended: (() => boolean) | undefined;
  const { wrapper } = await createConsoleWrapper({ client });
  const { unmount } = renderHook(
    () =>
      Synchronizer.use([
        {
          name: "listener",
          use: () => ({
            listen: (params) => {
              ended = params.ended;
              return () => {};
            },
          }),
        },
      ]),
    { wrapper },
  );
  await waitFor(() => expect(ended?.()).toBe(false));
  return { ended: () => ended?.(), unmount };
};

// Renders a synchronizer with one reconciler. reconciles reads how many times it ran.
const renderCounter = async (client: Client) => {
  let count = 0;
  const { wrapper } = await createConsoleWrapper({ client });
  const { result } = renderHook(
    () =>
      Synchronizer.use([
        {
          name: "counter",
          use: () => ({
            reconcile: () => {
              count++;
            },
          }),
        },
      ]),
    { wrapper },
  );
  return { result, reconciles: () => count };
};

// Creates a client whose stream went live before the first check named the cluster.
// publish sends the status with the given cluster key to the hook.
const createKeylessClient = async () => {
  const local = createTestClient();
  await local.connect();
  const live = local.connection.status;
  if (live.variant === "error") throw new Error(live.message);
  const early = { ...live, details: { ...live.details, epoch: 1, clusterKey: "" } };
  vi.spyOn(local.connection, "status", "get").mockReturnValue(early);
  const listeners: Array<(status: connection.Status) => void> = [];
  vi.spyOn(local.connection, "onChange").mockImplementation((listener) => {
    listeners.push(listener);
    return () => {};
  });
  const publish = (clusterKey: string): void =>
    listeners.forEach((l) =>
      l({ ...early, details: { ...early.details, clusterKey } }),
    );
  return { local, publish, clusterKey: live.details.clusterKey };
};

// Renders a synchronizer whose pass n waits on gates[n]. passes reads how many passes
// started.
const renderGated = async (client: Client, gates: PromiseWithResolvers<void>[]) => {
  let count = 0;
  const { wrapper } = await createConsoleWrapper({ client });
  const { result } = renderHook(
    () =>
      Synchronizer.use([
        {
          name: "gated",
          use: () => ({
            reconcile: async () => {
              await gates[count++].promise;
            },
          }),
        },
      ]),
    { wrapper },
  );
  return { result, passes: () => count };
};

describe("Synchronizer.use", () => {
  it("should run reconciles sequentially in declaration order", async () => {
    const calls: string[] = [];
    const { promise: gate, resolve: release } = Promise.withResolvers<void>();
    const { wrapper } = await createConsoleWrapper({ client });
    await waitForClusterKey(client);
    renderHook(() => Synchronizer.use(createGatedEntries(calls, gate)), { wrapper });
    await waitFor(() => expect(calls).toContain("first:start"));
    expect(calls).not.toContain("second");
    release();
    await waitFor(() => expect(calls).toContain("second"));
    expect(calls).toEqual(["first:start", "first:end", "second"]);
  });

  it("should stop a pass once the hook unmounts", async () => {
    const calls: string[] = [];
    const { promise: gate, resolve: release } = Promise.withResolvers<void>();
    const { wrapper } = await createConsoleWrapper({ client });
    await waitForClusterKey(client);
    const { unmount } = renderHook(
      () => Synchronizer.use(createGatedEntries(calls, gate)),
      { wrapper },
    );
    await waitFor(() => expect(calls).toContain("first:start"));
    unmount();
    release();
    await waitFor(() => expect(calls).toContain("first:end"));
    await gate;
    expect(calls).toEqual(["first:start", "first:end"]);
  });

  it("should tell a reconcile that its pass ended", async () => {
    const seen: boolean[] = [];
    const { promise: gate, resolve: release } = Promise.withResolvers<void>();
    const { wrapper } = await createConsoleWrapper({ client });
    const { unmount } = renderHook(
      () =>
        Synchronizer.use([
          {
            name: "first",
            use: () => ({
              reconcile: async ({ ended }) => {
                seen.push(ended());
                await gate;
                seen.push(ended());
              },
            }),
          },
        ]),
      { wrapper },
    );
    await waitFor(() => expect(seen).toEqual([false]));
    unmount();
    release();
    await waitFor(() => expect(seen).toEqual([false, true]));
  });

  it("should drop a pass whose client closes while it runs", async () => {
    const error = vi.spyOn(console, "error");
    try {
      const closing = createTestClient();
      const calls: string[] = [];
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const { wrapper } = await createConsoleWrapper({ client: closing });
      await waitForClusterKey(closing);
      renderHook(
        () =>
          Synchronizer.use([
            {
              name: "first",
              use: () => ({
                reconcile: async () => {
                  calls.push("first:start");
                  await gate;
                  throw new Error("closed under the pass");
                },
              }),
            },
            {
              name: "second",
              use: () => ({
                reconcile: () => {
                  calls.push("second");
                },
              }),
            },
          ]),
        { wrapper },
      );
      await waitFor(() => expect(calls).toContain("first:start"));
      await closing.close();
      release();
      await gate;
      await scheduler.nextTask();
      expect(calls).toEqual(["first:start"]);
      expect(error).not.toHaveBeenCalled();
    } finally {
      error.mockRestore();
    }
  });

  it("should keep reconciling after an earlier synchronizer fails", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const calls: string[] = [];
      const { wrapper } = await createConsoleWrapper({ client });
      renderHook(
        () =>
          Synchronizer.use([
            {
              name: "broken",
              use: () => ({
                reconcile: () => {
                  throw new Error("broken");
                },
              }),
            },
            {
              name: "healthy",
              use: () => ({
                reconcile: () => {
                  calls.push("healthy");
                },
              }),
            },
          ]),
        { wrapper },
      );
      await waitFor(() => expect(calls).toContain("healthy"));
      expect(error).toHaveBeenCalledWith("broken reconcile failed", expect.any(Error));
    } finally {
      error.mockRestore();
    }
  });

  it("should mount listeners before the first reconcile and tear down on unmount", async () => {
    const calls: string[] = [];
    let destroyed = false;
    const { wrapper } = await createConsoleWrapper({ client });
    const { unmount } = renderHook(
      () =>
        Synchronizer.use([
          {
            name: "listener",
            use: () => ({
              reconcile: () => {
                calls.push("reconcile");
              },
              listen: () => {
                calls.push("listen");
                return () => {
                  destroyed = true;
                };
              },
            }),
          },
        ]),
      { wrapper },
    );
    await waitFor(() => expect(calls).toContain("reconcile"));
    expect(calls[0]).toEqual("listen");
    unmount();
    expect(destroyed).toBe(true);
  });

  it("should tell a listener that its client closed", async () => {
    const closing = createTestClient();
    const { ended } = await renderListener(closing);
    await closing.close();
    expect(ended()).toBe(true);
  });

  it("should tell a listener that it was torn down", async () => {
    const { ended, unmount } = await renderListener(client);
    unmount();
    expect(ended()).toBe(true);
  });

  it("should report verified only after a full pass completes", async () => {
    const { promise: gate, resolve: release } = Promise.withResolvers<void>();
    const { wrapper } = await createConsoleWrapper({ client });
    const { result } = renderHook(
      () =>
        Synchronizer.use([
          {
            name: "slow",
            use: () => ({
              reconcile: async () => {
                await gate;
              },
            }),
          },
        ]),
      { wrapper },
    );
    expect(result.current).toBe(false);
    release();
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should re-run reconciles when the connection epoch advances", async () => {
    const retry: breaker.Config = {
      baseInterval: TimeSpan.milliseconds(10),
      maxInterval: TimeSpan.milliseconds(50),
      scale: 1.5,
    };
    const { proxy, client: local } = await createProxiedTestClient({
      retry,
      onRetry: quiet,
    });
    const { result, reconciles } = await renderCounter(local);
    await waitFor(() => expect(result.current).toBe(true));
    const settled = reconciles();
    await proxy.sever();
    await proxy.restore();
    // The reopened stream may have missed changes, so the host re-verifies.
    await waitFor(() => expect(reconciles()).toBeGreaterThan(settled));
    await waitFor(() => expect(result.current).toBe(true));
  });

  it("should reconcile again when the first check names the cluster after contact", async () => {
    const { local, publish, clusterKey } = await createKeylessClient();
    const gates = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
    gates[0].resolve();
    const { result, passes } = await renderGated(local, gates);
    await waitFor(() => expect(result.current).toBe(true));
    expect(passes()).toEqual(1);
    publish(clusterKey);
    await waitFor(() => expect(result.current).toBe(false));
    expect(passes()).toEqual(2);
    gates[1].resolve();
    await waitFor(() => expect(result.current).toBe(true));
    publish(clusterKey);
    await scheduler.nextTask();
    expect(passes()).toEqual(2);
    await local.close();
  });

  it("should not verify when a keyless pass ends after the key arrives", async () => {
    const { local, publish, clusterKey } = await createKeylessClient();
    const gates = [Promise.withResolvers<void>(), Promise.withResolvers<void>()];
    const { result, passes } = await renderGated(local, gates);
    await waitFor(() => expect(passes()).toEqual(1));
    publish(clusterKey);
    await waitFor(() => expect(passes()).toEqual(2));
    gates[0].resolve();
    await gates[0].promise;
    await scheduler.nextTask();
    expect(result.current).toBe(false);
    gates[1].resolve();
    await waitFor(() => expect(result.current).toBe(true));
    await local.close();
  });

  it("should verify when the Core denies the stream of changes", async () => {
    const denied = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [label.resourceID("")],
      actions: ["retrieve"],
    });
    // A denial before the first check would add a pass once the check names the
    // cluster.
    await expect
      .poll(() => {
        const { streamDenied, clusterKey } = denied.connection.status.details;
        return streamDenied && clusterKey !== "";
      })
      .toBe(true);
    const { result, reconciles } = await renderCounter(denied);
    await waitFor(() => expect(result.current).toBe(true));
    expect(denied.connection.status.details.streamDenied).toBe(true);
    expect(denied.connection.status.details.epoch).toEqual(0);
    expect(reconciles()).toEqual(1);
    await denied.close();
  });

  it("should verify again when another Core takes the address of a denied stream", async () => {
    const denied = await createTestClientWithPolicy(client, {
      name: "test",
      objects: [label.resourceID("")],
      actions: ["retrieve"],
    });
    // A denial can come before the first check fills the cluster key, and the hook
    // reads its first key as no replacement.
    await expect
      .poll(() => {
        const { streamDenied, clusterKey } = denied.connection.status.details;
        return streamDenied && clusterKey !== "";
      })
      .toBe(true);
    // One Core serves the specs, so the spec publishes what the next Cores report.
    const listeners: Array<(status: connection.Status) => void> = [];
    vi.spyOn(denied.connection, "onChange").mockImplementation((listener) => {
      listeners.push(listener);
      return () => {};
    });
    const publish = (details: Partial<connection.StatusDetails>): void => {
      const status = denied.connection.status;
      if (status.variant === "error") throw new Error(status.message);
      const next = { ...status, details: { ...status.details, ...details } };
      listeners.forEach((listener) => listener(next));
    };
    const gates = [
      Promise.withResolvers<void>(),
      Promise.withResolvers<void>(),
      Promise.withResolvers<void>(),
    ];
    gates[0].resolve();
    gates[2].resolve();
    let passes = 0;
    const { wrapper } = await createConsoleWrapper({ client: denied });
    const { result } = renderHook(
      () =>
        Synchronizer.use([
          {
            name: "gated",
            use: () => ({
              reconcile: async () => {
                const gate = gates[passes++];
                await gate.promise;
              },
            }),
          },
        ]),
      { wrapper },
    );
    await waitFor(() => expect(result.current).toBe(true));
    publish({ clusterKey: "second", streamDenied: false, epoch: 0 });
    await waitFor(() => expect(result.current).toBe(false));
    publish({ clusterKey: "second", streamDenied: true });
    await waitFor(() => expect(passes).toEqual(2));
    publish({ clusterKey: "third", streamDenied: false });
    gates[1].resolve();
    await scheduler.nextTask();
    expect(result.current).toBe(false);
    publish({ clusterKey: "third", streamDenied: true });
    await waitFor(() => expect(result.current).toBe(true));
    expect(passes).toEqual(3);
    await denied.close();
  });

  it("should not invoke anything without a client", async () => {
    const calls: string[] = [];
    const { wrapper } = await createConsoleWrapper({ client: null });
    renderHook(
      () =>
        Synchronizer.use([
          {
            name: "idle",
            use: () => ({
              reconcile: () => {
                calls.push("reconcile");
              },
              listen: () => {
                calls.push("listen");
                return () => {};
              },
            }),
          },
        ]),
      { wrapper },
    );
    await sleep.sleep(TimeSpan.milliseconds(50));
    expect(calls).toEqual([]);
  });
});
