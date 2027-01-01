// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { sleep, TimeSpan } from "@synnaxlabs/x";
import { afterAll, onTestFinished, TestRunner, vi } from "vitest";

import Synnax, { type SynnaxParams } from "@/client";
import { AccessDeniedError } from "@/errors";
import { testCoreAddress } from "@/testutil/address";
import { createSeverableProxy, type SeverableProxy } from "@/testutil/proxy";

/** The root credentials of the test Core. */
export const TEST_CREDENTIALS = {
  username: "synnax",
  password: "synnax-test-password",
};

/**
 * @returns the params of a client that signs in to the test Core as root.
 * @throws where {@link testCoreAddress} does.
 */
export const testClientParams = (): SynnaxParams => ({
  ...testCoreAddress(),
  ...TEST_CREDENTIALS,
  // The test Core runs with --insecure.
  insecure: true,
  retry: {
    maxRetries: 4,
    baseInterval: TimeSpan.seconds(1),
    scale: 1.5,
  },
  // An exhausted budget still throws, so a retry that succeeds is not a failure.
  onRetry: () => {},
});

// Vitest drops an afterAll registered mid-test, so this module-level hook registers
// during spec collection and closes the clients that outlive a test.
const openClients: Synnax[] = [];
// Awaited so every close finishes before vitest tears down the worker; a close
// still in flight at teardown races its logging against the closing RPC channel.
afterAll(async () => {
  const results = await Promise.allSettled(openClients.map((client) => client.close()));
  const failures = results.filter((result) => result.status === "rejected");
  if (failures.length > 0)
    throw new AggregateError(
      failures.map((failure) => failure.reason),
      "failed to close test clients",
    );
});

/** Reports whether the error, or any error in its cause chain, is an access denial. */
const isDenial = (err: unknown): boolean =>
  AccessDeniedError.matches(err) ||
  (err instanceof Error && err.cause != null && isDenial(err.cause));

const logAllButDenials = (err: Error): void => {
  if (!isDenial(err)) console.error(err);
};

// The Core refuses a restricted user by design, and work the client runs on its own
// reports each refusal as an internal error. Root is never refused, so only a client of
// another user drops denials.
const createClient = ({
  onInternalError,
  ...params
}: Partial<SynnaxParams> = {}): Synnax => {
  const restricted =
    params.username != null && params.username !== TEST_CREDENTIALS.username;
  if (onInternalError == null && restricted) onInternalError = logAllButDenials;
  return new Synnax({ ...testClientParams(), ...params, onInternalError });
};

/**
 * Creates a client connected to the local test cluster. A client made inside a test or
 * its hooks closes when that test finishes, and any other closes once every test in the
 * spec file has finished, so callers do not need to close it themselves. Unless params
 * give a handler, a client that signs in as a user other than root logs every internal
 * error but an access denial.
 */
export const createTestClient = (params?: Partial<SynnaxParams>): Synnax => {
  // An open client keeps its change stream, so later tests would pay for its frames.
  if (TestRunner.getCurrentTest() == null) return createFileTestClient(params);
  const client = createClient(params);
  onTestFinished(async () => await client.close());
  return client;
};

/**
 * Creates a client connected to the local test cluster that stays open until every test
 * in the current spec file has finished, for a client that a spec reuses across tests.
 * It handles internal errors as {@link createTestClient} does.
 */
export const createFileTestClient = (params?: Partial<SynnaxParams>): Synnax => {
  const client = createClient(params);
  openClients.push(client);
  return client;
};

export interface ProxiedTestClient {
  proxy: SeverableProxy;
  client: Synnax;
}

/**
 * Creates a client that reaches the local test cluster through a severable proxy. Call
 * it inside a test: the proxy and the client close when that test finishes.
 */
export const createProxiedTestClient = async (
  params?: Partial<SynnaxParams>,
): Promise<ProxiedTestClient> => {
  const proxy = await createSeverableProxy();
  const client = new Synnax({
    ...testClientParams(),
    ...params,
    // The proxy listens on this machine, even when the Core runs on another.
    host: "localhost",
    port: proxy.port,
  });
  onTestFinished(async () => {
    // A blackholed stream never acknowledges a close, so the proxy goes first.
    await proxy.close();
    await client.close();
  });
  return { proxy, client };
};

/** Spies on the client's unary send so specs can count requests on the wire. */
export const spyOnSend = (client: Synnax, field: "transport" = "transport") =>
  vi.spyOn(client[field].unary, "send");

/** Spies on the downloads of client, such as the requests of a read. */
export const spyOnDownload = (client: Synnax, field: "transport" = "transport") =>
  vi.spyOn(client[field].file, "download");

/**
 * @returns the request bodies that send carried to target. The client sends requests
 * of its own in the background, so specs check one target, not every call.
 */
export const requestsTo = (
  send: ReturnType<typeof spyOnSend>,
  target: string,
): unknown[] => send.mock.calls.filter(([t]) => t === target).map(([, req]) => req);

/** @returns whether the request reads the channel slots of a task. */
export const readsChannelSlots = (target: string, req: unknown): boolean =>
  target === "/task/retrieve" &&
  (req as { includeChannelSlots?: boolean }).includeChannelSlots === true;

/**
 * @returns the request bodies that send carried to target for the document with the
 * key. The client sends a document's dispatch after the Core answers the one before
 * it, so a dispatch that an earlier spec made can go out while a later spec runs. A
 * spec reads only the dispatches to its own documents.
 */
export const dispatchesTo = (
  send: ReturnType<typeof spyOnSend>,
  target: string,
  key: string | number,
): unknown[] =>
  requestsTo(send, target).filter(
    (req) => typeof req === "object" && req != null && "key" in req && req.key === key,
  );

/** Records each response to target from now on, as the promise the caller awaits. */
export const recordResponses = (
  client: Synnax,
  target: string,
  field: "transport" = "transport",
): Promise<unknown>[] => {
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  const responses: Promise<unknown>[] = [];
  vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    const res = send(...args);
    if (args[0] === target) responses.push(res);
    return await res;
  });
  return responses;
};

/**
 * Holds back for the span each response to a request that matches, until the calling
 * test finishes. Returns the spy on send, which records each request.
 */
export const delayResponses = (
  client: Synnax,
  matches: (target: string, req: unknown) => boolean,
  span: TimeSpan,
  field: "transport" = "transport",
) => {
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    const res = await send(...args);
    if (matches(args[0], args[1])) await sleep.sleep(span);
    return res;
  });
  onTestFinished(() => spy.mockRestore());
  return spy;
};

/**
 * Holds each request to target, or each that target matches, until release is called,
 * so the Core does not get it. sent counts the held requests. Call it inside a test:
 * the hold ends when that test finishes.
 */
export const holdRequests = (
  client: Synnax,
  target: string | ((target: string, req: unknown) => boolean),
  field: "transport" = "transport",
) => {
  const matches = typeof target === "string" ? (t: string) => t === target : target;
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  const released = Promise.withResolvers<void>();
  let sent = 0;
  const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    if (matches(args[0], args[1])) {
      sent++;
      await released.promise;
    }
    return await send(...args);
  });
  onTestFinished(() => {
    released.resolve();
    spy.mockRestore();
  });
  return { release: () => released.resolve(), sent: () => sent };
};

/**
 * Holds each frame that a stream of client reads from engage until release, as a slow
 * stream would, so the response to a request can arrive before the changes it made.
 * held counts the held frames. Call it before the client opens a stream, inside a test:
 * the hold ends when that test finishes.
 */
export const holdChanges = (client: Synnax) => {
  const released = Promise.withResolvers<void>();
  let engaged = false;
  let held = 0;
  const open = client.openStreamer.bind(client);
  const spy = vi.spyOn(client, "openStreamer").mockImplementation(async (config) => {
    const streamer = await open(config);
    const read = streamer.read.bind(streamer);
    vi.spyOn(streamer, "read").mockImplementation(async () => {
      const frame = await read();
      if (engaged) {
        held++;
        await released.promise;
      }
      return frame;
    });
    return streamer;
  });
  onTestFinished(() => {
    released.resolve();
    spy.mockRestore();
  });
  return {
    engage: () => {
      engaged = true;
    },
    release: () => released.resolve(),
    held: () => held,
  };
};

/**
 * Tracks each request that client sends from now on. idle is true while no request
 * waits for its response. Call it inside a test: the tracking ends when that test
 * finishes.
 */
export const trackRequests = (client: Synnax, field: "transport" = "transport") => {
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  let waiting = 0;
  const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    waiting++;
    try {
      return await send(...args);
    } finally {
      waiting--;
    }
  });
  onTestFinished(() => spy.mockRestore());
  return { idle: () => waiting === 0 };
};

const CURRENT_POLL_INTERVAL = TimeSpan.milliseconds(20);

/**
 * Waits until the client's cache is current: its change stream is live and a reconcile
 * succeeded after the stream last went live or missed changes, so a lookup that the
 * cache can answer sends no request.
 */
export const waitForCacheCurrent = async (
  client: Synnax,
  field: "cache" = "cache",
): Promise<void> => {
  // The test timeout is the only limit, since a browser can stall for several seconds.
  // The signal aborts on it, so a timed-out test never resumes on a shared client.
  const signal = TestRunner.getCurrentTest()?.context.signal;
  while (!client[field].current) {
    if (client.connection.status.variant === "disabled")
      throw new Error("the client closed before its cache was current");
    await sleep.sleep(CURRENT_POLL_INTERVAL);
    signal?.throwIfAborted();
  }
};

const RECONCILED =
  "the cache reconciled during the request count, so the count is void";

/** Thrown by a {@link RequestCount} when the client's cache reconciled during it. */
export class CacheReconciledError extends Error {
  constructor() {
    super(RECONCILED);
    this.name = CacheReconciledError.name;
  }
}

/**
 * Retries a test that threw a {@link CacheReconciledError}, and no other error, so the
 * test counts its requests again. The condition is a pattern on the message: under
 * Node, Vitest does not call a function condition, so it would retry every failure.
 */
export const RECONCILE_RETRY = { count: 2, condition: new RegExp(`^${RECONCILED}$`) };

/** Longer than the 100 ms debounce of the refetch that a miss or a go-live starts. */
const QUIET = TimeSpan.milliseconds(250);

/** The requests that a client sent while its cache stayed current. */
export interface RequestCount {
  /**
   * @returns the bodies of the requests to target since the count started.
   * @throws {CacheReconciledError} if the change stream missed changes or dropped
   * during the count.
   */
  to: (target: string) => unknown[];
  /** Starts the count again, as {@link countRequests} starts it. */
  clear: () => Promise<void>;
}

/**
 * Counts the requests that the client sends until the test finishes. The count starts
 * when the cache is current and no miss or drop came for longer than a refetch
 * debounce, so a refetch that a miss or a reconnect started is not in it. A miss or a
 * drop during the count starts a reconcile that fetches what the cache holds, so the
 * count is then void.
 */
export const countRequests = async (
  client: Synnax,
  field: "cache" = "cache",
): Promise<RequestCount> => {
  const cache = client[field];
  const send = spyOnSend(client);
  let reconciled = false;
  const reconcile = (): void => {
    reconciled = true;
  };
  const stops = [cache.onMissed(reconcile), cache.onStreamDown(reconcile)];
  onTestFinished(() => {
    for (const stop of stops) stop();
    send.mockRestore();
  });
  const clear = async (): Promise<void> => {
    do {
      await waitForCacheCurrent(client, field);
      reconciled = false;
      await sleep.sleep(QUIET);
    } while (reconciled || !cache.current);
    send.mockClear();
  };
  await clear();
  return {
    to: (target) => {
      if (reconciled) throw new CacheReconciledError();
      return requestsTo(send, target);
    },
    clear,
  };
};

export interface RequestHold {
  /** Holds each matching request while engaged. Give it to the client as middleware. */
  middleware: Middleware;
  /** Starts holding the matching requests. */
  engage: () => void;
  /** Sends the held requests on to the Core, and stops holding later ones. */
  release: () => void;
}

/**
 * Creates a hold on each request whose target the predicate matches. A client built
 * with the hold's middleware sends those requests on as usual until engage is called,
 * then holds them until release is called. Engage after the client's setup reads.
 */
export const createRequestHold = (
  matches: (target: string) => boolean,
): RequestHold => {
  const released = Promise.withResolvers<void>();
  let engaged = false;
  return {
    middleware: async (ctx, next) => {
      if (engaged && matches(ctx.target)) await released.promise;
      return await next(ctx);
    },
    engage: () => {
      engaged = true;
    },
    release: () => released.resolve(),
  };
};

/** Rejects with error each request for which matches is true. Sends the others on. */
export const rejectRequests = (
  client: Synnax,
  matches: (target: string, req: unknown) => boolean,
  error: Error,
  field: "transport" = "transport",
) => {
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  return vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    if (matches(args[0], args[1])) throw error;
    return await send(...args);
  });
};

/**
 * Fails each request to target, or each request that target matches, with the error, so
 * the Core does not get it. Call it inside a test: the failures end when that test
 * finishes. failed returns the count of requests that failed.
 */
export const failRequests = (
  client: Synnax,
  target: string | ((target: string, req: unknown) => boolean),
  error: Error,
  field: "transport" = "transport",
) => {
  const matches = typeof target === "string" ? (t: string) => t === target : target;
  const { unary } = client[field];
  const send = unary.send.bind(unary);
  let failed = 0;
  const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    if (matches(args[0], args[1])) {
      failed++;
      throw error;
    }
    return await send(...args);
  });
  onTestFinished(() => spy.mockRestore());
  return { failed: () => failed };
};

/**
 * Holds each response to target, or to each request that target matches, until release
 * is called or the test finishes. A held request that fails holds its error too.
 * responded resolves when the first held response arrives, and sent returns the count
 * of held requests. via picks the transport client: auth requests use unaryNoRetry.
 */
export const holdResponses = (
  client: Synnax,
  target: string | ((target: string, req: unknown) => boolean),
  field: "transport" = "transport",
  via: "unary" | "unaryNoRetry" = "unary",
) => {
  const matches = typeof target === "string" ? (t: string) => t === target : target;
  const unary = client[field][via];
  const send = unary.send.bind(unary);
  const { promise: responded, resolve: respond } = Promise.withResolvers<void>();
  const { promise: released, resolve: release } = Promise.withResolvers<void>();
  let sent = 0;
  const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
    const held = matches(args[0], args[1]);
    if (held) sent++;
    const res = send(...args);
    if (held) {
      await res.catch(() => undefined);
      respond();
      await released;
    }
    return await res;
  });
  onTestFinished(() => {
    release();
    spy.mockRestore();
  });
  return { responded, release, sent: () => sent };
};
