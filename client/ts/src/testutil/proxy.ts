// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Socket } from "node:net";
import type { Transform } from "node:stream";

import { type breaker, TimeSpan } from "@synnaxlabs/x";

import { testCoreAddress } from "@/testutil/address";

const MAX_LAG = TimeSpan.milliseconds(100);

/**
 * Retry policy for a client pointed at a severable proxy. A spec drives its own
 * retries, so the client's must finish well inside one assertion budget: the
 * default policy waits seconds per request and outlasts a single `expect.poll`
 * attempt, which reports as a timeout rather than the real answer.
 */
export const FAST_RETRY: breaker.Config = {
  baseInterval: TimeSpan.milliseconds(10),
  maxInterval: TimeSpan.milliseconds(50),
  scale: 1.5,
};

/** What the proxy holds back from the clients' WebSockets. */
export interface StreamHold {
  /** The number of chunks that the proxy holds. */
  held: () => number;
  /** Forwards the oldest chunk that the proxy holds on each WebSocket. */
  releaseOne: () => void;
  /** Forwards every chunk that the proxy holds, and stops holding. */
  release: () => void;
}

export interface SeverableProxyTarget {
  host?: string;
  port?: number;
}

export interface SeverableProxy {
  /** Port the proxy accepts connections on. Point the client here. */
  port: number;
  /** Drops every live connection and refuses new ones, as if the cluster died. */
  sever: () => Promise<void>;
  /**
   * Silently kills every live WebSocket connection, modeling a half-open socket (NAT
   * timeout, VPN drop, laptop sleep): the cluster side is destroyed while the client
   * side is held open with its writes discarded, so no close or reset ever reaches the
   * client. New connections still forward. Returns how many connections were
   * blackholed.
   */
  blackholeStreams: () => number;
  /**
   * Holds every new WebSocket upgrade open without forwarding it, as if the link
   * stalled, including an upgrade on a pooled HTTP connection. Open streams and HTTP
   * requests still forward, so a stream that reopens reaches its dial without waiting
   * on a request. Returns a function that forwards new upgrades again.
   */
  stallNewConnections: () => () => void;
  /**
   * Limits every connection to the given rate from the cluster to the client, as a
   * slow link. The proxy reads from the cluster only as fast as it forwards, so the
   * cluster's writes wait as they would on the slow link. Returns a function that
   * removes the limit.
   */
  limitBandwidth: (bytesPerSecond: number) => () => void;
  /**
   * Holds what the cluster sends on each WebSocket once the client has sent its first
   * message on it, as a link that delays one direction. The upgrade and HTTP requests
   * forward at once, so the cluster streams to a client that does not see it yet.
   */
  holdStreams: () => StreamHold;
  /** Accepts connections again on the same port. */
  restore: () => Promise<void>;
  /** Shuts the proxy down for good. */
  close: () => Promise<void>;
}

interface ProxiedPair {
  downstream: Socket;
  upstream: Socket;
  /** Forwards from upstream to downstream at the bandwidth limit. */
  limiter: Transform;
  /** Whether a WebSocket upgrade was observed on this connection. */
  ws: boolean;
  hold: PairHold;
}

interface PairHold {
  /** Whether the cluster accepted the WebSocket upgrade. */
  switched: boolean;
  /** Whether the client sent a message on the WebSocket. */
  sent: boolean;
  chunks: Buffer[];
}

/**
 * Creates a TCP proxy in front of the live test cluster so specs can simulate
 * cluster downtime without touching the cluster itself. Connect a client to
 * the returned port, then sever() and restore() the link.
 */
export const createSeverableProxy = async (
  target: SeverableProxyTarget = {},
): Promise<SeverableProxy> => {
  // Imported here so that the test utilities load in a browser.
  const { connect, createServer } = await import("node:net");
  const { Transform } = await import("node:stream");
  const { host, port } = { ...testCoreAddress(), ...target };
  const pairs = new Set<ProxiedPair>();
  // Client-side sockets of blackholed connections: held open, silent, until the proxy
  // is severed or closed.
  const zombies = new Set<Socket>();
  let severed = false;
  let stalled = false;
  let bytesPerSecond: number | null = null;
  let holding = false;
  const newLimiter = (hold: PairHold): Transform => {
    // When the bytes forwarded so far are due at the limit, in milliseconds. A timer
    // that fires late on a loaded machine shortens the next waits, so the rate holds.
    // An idle link saves up at most MAX_LAG of sending.
    let due = 0;
    return new Transform({
      transform: (chunk: Buffer, _, callback) => {
        if (holding && hold.sent) {
          hold.chunks.push(chunk);
          return callback();
        }
        if (!hold.switched) hold.switched = isSwitch(chunk);
        if (bytesPerSecond == null) return callback(null, chunk);
        const now = performance.now();
        due = Math.max(due, now - MAX_LAG.milliseconds);
        due += (chunk.length / bytesPerSecond) * 1000;
        setTimeout(() => callback(null, chunk), Math.max(due - now, 0));
      },
    });
  };
  const isUpgrade = (chunk: Buffer): boolean =>
    /upgrade:\s*websocket/i.test(chunk.toString("latin1"));
  const isSwitch = (chunk: Buffer): boolean =>
    chunk.toString("latin1").startsWith("HTTP/1.1 101");
  // Cuts the pair off from the cluster and holds the client side open and silent.
  const blackhole = (pair: ProxiedPair): void => {
    const { downstream, upstream, limiter } = pair;
    downstream.unpipe(upstream);
    upstream.unpipe(limiter);
    limiter.unpipe(downstream);
    limiter.destroy();
    for (const socket of [downstream, upstream]) {
      socket.removeAllListeners("close");
      socket.removeAllListeners("error");
      socket.on("error", () => {});
    }
    // Discard anything the client still writes so backpressure cannot close the
    // socket on the proxy's behalf.
    downstream.on("data", () => {});
    // A pipe that already took the current chunk can pause the socket after this.
    queueMicrotask(() => downstream.resume());
    upstream.destroy();
    pairs.delete(pair);
    zombies.add(downstream);
  };
  const server = createServer((downstream) => {
    // A connection the kernel accepted before the sever is still delivered after it,
    // and forwarding it would let a request through a severed link.
    if (severed) {
      downstream.destroy();
      return;
    }
    const upstream = connect(port, host);
    const hold: PairHold = { switched: false, sent: false, chunks: [] };
    const limiter = newLimiter(hold);
    const pair: ProxiedPair = { downstream, upstream, limiter, ws: false, hold };
    pairs.add(pair);
    // The upgrade can arrive on any request of a pooled keep-alive connection, not just
    // the first, so every chunk is sniffed until one is seen. Registered before the
    // pipe, so a stalled upgrade never reaches the cluster.
    downstream.on("data", (chunk: Buffer) => {
      if (hold.switched) hold.sent = true;
      if (pair.ws || !isUpgrade(chunk)) return;
      if (stalled) return blackhole(pair);
      pair.ws = true;
    });
    const destroy = (): void => {
      pairs.delete(pair);
      downstream.destroy();
      upstream.destroy();
      limiter.destroy();
    };
    downstream.on("error", destroy);
    upstream.on("error", destroy);
    downstream.on("close", destroy);
    upstream.on("close", destroy);
    downstream.pipe(upstream);
    upstream.pipe(limiter).pipe(downstream);
  });
  const listen = async (listenPort: number): Promise<void> =>
    await new Promise((resolve, reject) => {
      server.once("error", reject);
      server.listen(listenPort, () => {
        server.removeListener("error", reject);
        resolve();
      });
    });
  await listen(0);
  const address = server.address();
  if (address == null || typeof address === "string")
    throw new Error("proxy failed to bind a port");
  const boundPort = address.port;
  const sever = async (): Promise<void> => {
    severed = true;
    const closed = new Promise<void>((resolve) => server.close(() => resolve()));
    for (const { downstream, upstream } of pairs) {
      downstream.destroy();
      upstream.destroy();
    }
    pairs.clear();
    for (const socket of zombies) socket.destroy();
    zombies.clear();
    await closed;
  };
  const blackholeStreams = (): number => {
    let count = 0;
    for (const pair of [...pairs]) {
      if (!pair.ws) continue;
      count += 1;
      blackhole(pair);
    }
    return count;
  };
  return {
    port: boundPort,
    sever,
    blackholeStreams,
    stallNewConnections: () => {
      stalled = true;
      return () => {
        stalled = false;
      };
    },
    limitBandwidth: (limit) => {
      bytesPerSecond = limit;
      return () => {
        bytesPerSecond = null;
      };
    },
    holdStreams: () => {
      holding = true;
      return {
        held: () => [...pairs].reduce((n, { hold }) => n + hold.chunks.length, 0),
        releaseOne: () => {
          for (const { hold, limiter } of pairs) {
            const chunk = hold.chunks.shift();
            if (chunk != null) limiter.push(chunk);
          }
        },
        release: () => {
          holding = false;
          for (const { hold, limiter } of pairs) {
            for (const chunk of hold.chunks) limiter.push(chunk);
            hold.chunks = [];
          }
        },
      };
    },
    restore: async () => {
      severed = false;
      await listen(boundPort);
    },
    close: sever,
  };
};
