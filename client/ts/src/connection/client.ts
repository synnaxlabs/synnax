// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  lost,
  type Middleware,
  type Replayable,
  REQUEST_SIZE_LIMIT,
  type UnaryClient,
  viaTLSProxy,
} from "@synnaxlabs/freighter";
import {
  breaker,
  ClockSkewCalculator,
  type CrudeTimeSpan,
  type destructor,
  errors,
  observe,
  sync,
  TimeSpan,
  TimeStamp,
  url,
} from "@synnaxlabs/x";
import * as z from "zod";

import { auth } from "@/auth";
import { lifecycle } from "@/connection/lifecycle";
import {
  awaitConnected,
  type Config,
  DEFAULT_ESCALATE_AFTER,
  type Handle,
  type Info,
  type Status,
} from "@/connection/status";
import { version } from "@/connection/version";
import { env } from "@/env";
import {
  AuthError,
  createErrorsMiddleware,
  DisconnectedError,
  InProgressError,
  InternalError,
  isConnectionError,
  isStreamRefusal,
  isTLSError,
  LinkError,
  LinkReleaseError,
} from "@/errors";
import { license } from "@/license";
import { Transport } from "@/transport";

const CHECK_ENDPOINT = "/connectivity/check";

/** The header that carries the idempotency key of a create. */
const IDEMPOTENCY_KEY = "idempotency-key";

const routeZ = z.object({ path: z.string(), keyed: z.boolean() });

const largeRouteZ = z.object({ path: z.string(), sizeLimit: z.number() });

const checkReqZ = z.object({ replayableHash: z.string() });

const checkResZ = z.object({
  clusterKey: z.string(),
  nodeVersion: z.string(),
  nodeKey: z.number(),
  nodeTime: TimeStamp.z,
  // The Core leaves the name out when nobody has given it one.
  name: z.string().optional(),
  license: license.stateZ.default("ok"),
  // The Core leaves the routes out when the request held their hash. A Core before
  // replayable routes leaves out all three fields, and one before large routes leaves
  // out largeRoutes.
  replayableRoutes: z.array(routeZ).nullish(),
  largeRoutes: z.array(largeRouteZ).nullish(),
  replayableHash: z.string().nullish(),
});

/** What a Core allows on its routes, as of its last answered check. */
interface Replay {
  /** The hash of the routes, which the next check sends. */
  hash: string;
  /** Maps the path of each route that the Core can replay to whether it is keyed. */
  routes: Map<string, boolean>;
  /** Maps the path of each route that takes larger requests to its limit in bytes. */
  sizeLimits: Map<string, number>;
}

const NO_REPLAY: Replay = { hash: "", routes: new Map(), sizeLimits: new Map() };

const nextReplay = (held: Replay, res: z.infer<typeof checkResZ>): Replay => {
  const { replayableHash: hash, replayableRoutes: routes } = res;
  if (hash == null) return NO_REPLAY;
  if (routes != null)
    return {
      hash,
      routes: new Map(routes.map(({ path, keyed }) => [path, keyed])),
      sizeLimits: new Map(res.largeRoutes?.map((r) => [r.path, r.sizeLimit])),
    };
  return hash === held.hash ? held : NO_REPLAY;
};

interface CheckResult {
  info: Info;
  replay: Replay;
}

/**
 * Runs a single connectivity check, measuring clock skew across the round trip.
 * A response proves authentication only when the transport carries the auth
 * middleware.
 * @throws {AuthError} if the cluster rejects the client's credentials.
 * @throws {Unreachable} if the cluster cannot be reached.
 */
const sendCheck = async (
  unary: UnaryClient,
  held: Replay = NO_REPLAY,
): Promise<CheckResult> => {
  const skew = new ClockSkewCalculator();
  skew.start();
  const res = await unary.send(
    CHECK_ENDPOINT,
    { replayableHash: held.hash },
    checkReqZ,
    checkResZ,
  );
  skew.end(res.nodeTime);
  return {
    info: {
      clusterKey: res.clusterKey,
      nodeVersion: res.nodeVersion,
      nodeKey: res.nodeKey,
      coreName: res.name,
      clockSkew: skew.skew,
      roundTrip: skew.roundTrip,
      license: res.license,
    },
    replay: nextReplay(held, res),
  };
};

const hasIdempotencyKey = (params?: Record<string, string>): boolean =>
  Object.keys(params ?? {}).some((k) => k.toLowerCase() === IDEMPOTENCY_KEY);

/** Address parameters for a one-shot connectivity check. */
export interface CheckParams {
  host: string;
  port: number | string;
  /** Whether to connect without TLS, to a Core that runs with --insecure. */
  insecure?: boolean;
  /** @deprecated Use insecure. Removed in 0.64. */
  secure?: boolean;
  /** Human-readable cluster name for status messages. */
  name?: string;
  /** The base URL of a TLS proxy to the Core. See the tlsProxy of the Synnax client. */
  tlsProxy?: string;
}

/**
 * Runs a one-shot connectivity check against the given cluster address and folds the
 * result into a status. Never rejects: failures of the check, and an insecure that
 * disagrees with the deprecated secure, land in the returned status. The deprecated
 * secure logs no warning here, as callers check in a loop; the client built from the
 * same params warns once.
 */
export const check = async (params: CheckParams): Promise<Status> => {
  const { host, port, name } = params;
  const cfg: Config = {
    clientVersion: __VERSION__,
    escalateAfter: 1,
    clockSkewThreshold: TimeSpan.seconds(1),
    requiresStream: false,
    name,
  };
  const initial = lifecycle.createInitialStatus(cfg);
  try {
    const insecure = env.resolveInsecure(params, { warn: false }) ?? false;
    const endpoint = new url.URL({ host, port: Number(port) });
    const connector =
      params.tlsProxy == null ? undefined : viaTLSProxy(params.tlsProxy);
    const transport = new Transport({ url: endpoint, insecure, connector });
    transport.use(createErrorsMiddleware(endpoint));
    const { info } = await sendCheck(transport.unaryNoRetry);
    return lifecycle.reduce(initial, { type: "check.success", info }, cfg);
  } catch (err) {
    const error = errors.fromUnknown(err);
    return lifecycle.reduce(initial, { type: "check.failure", error, attempt: 1 }, cfg);
  }
};

/** How hard the check loop is working. */
export type Mode = "checking" | "heartbeat" | "idle";

const modeFor = ({ variant, details }: Status): Mode => {
  switch (variant) {
    // warning is settled, not in progress: a denied stream checks on the
    // slow cadence like a healthy one
    case "success":
    case "warning":
      return "heartbeat";
    case "disabled":
      return "idle";
    case "error":
      return lifecycle.isSelfHealing(details.reason) ? "checking" : "idle";
    default:
      return "checking";
  }
};

const DEFAULT_RETRY: breaker.Config = {
  baseInterval: TimeSpan.seconds(1),
  // checks are one cheap request: a low cap keeps a returned cluster from
  // going unnoticed while backoff is escalated
  maxInterval: TimeSpan.seconds(5),
  maxRetries: Infinity,
  scale: 2,
  jitter: 0.25,
};

/**
 * The outside facts that can move the connection. Everything else that moves it
 * (check results, retry scheduling) the client observes itself.
 */
export type FactEvent = Extract<
  lifecycle.Event,
  {
    type:
      | "auth.success"
      | "auth.failure"
      | "stream.live"
      | "stream.drop"
      | "stream.denied"
      | "credentials.replaced"
      | "epoch.advanced";
  }
>;

/** Heartbeats between re-probes of a denied change stream. */
const DEFAULT_DENIED_STREAM_PROBE_AFTER = 10;

export interface ClientParams {
  /**
   * Check transport. Must carry the full middleware chain, auth included, so
   * that a check response proves authentication.
   */
  unary: UnaryClient;
  /**
   * Check transport without auth. When a Core answers a check with an error, a check
   * through it tells whether the Core is incompatible, since a login to such a Core
   * can fail first.
   */
  tokenless?: UnaryClient;
  /** Cluster address, used in error messages. */
  address: string;
  /** Human-readable cluster name for status messages. */
  name?: string;
  /** Version checked against the Core's. Defaults to this package's version. */
  clientVersion?: string;
  /** Consecutive check failures before escalating to error(unreachable). */
  escalateAfter?: number;
  clockSkewThreshold?: TimeSpan;
  /** Whether success requires a live change stream. */
  requiresStream?: boolean;
  /**
   * Degraded-check policy. `maxRetries` defaults to Infinity (never give up);
   * a finite value parks the loop once exhausted, until {@link Client.retryNow}.
   */
  retry?: breaker.Config;
  /** Check cadence while connected. Defaults to 30 seconds. */
  heartbeatInterval?: CrudeTimeSpan;
  /**
   * Heartbeats between re-probes of a denied change stream. Only a policy
   * change lifts a denial, and the client cannot hear about one. Defaults to 10.
   */
  deniedStreamProbeAfter?: number;
  /** Levers on the change stream, pulled when transitions demand it. */
  stream?: {
    /** Tears down cached state after a cluster replacement. */
    reset: () => Promise<void>;
    /** (Re)demands a live change stream. */
    ensure: () => Promise<void>;
  };
  /** Receives errors with no caller to throw to. Defaults to console logging. */
  onInternalError?: (error: Error) => void;
  /**
   * Receives each warning about clock skew or an incompatible Core version, and the
   * notice that the clock is in sync again. An error it throws goes to
   * onInternalError. Defaults to console.warn.
   */
  onWarning?: (message: string) => void;
}

/**
 * Owns a cluster connection's status: checks on a cadence, backs off while degraded,
 * folds outside facts ({@link Client.notify}) into the status, and notifies observers
 * on material changes. The check loop starts on construction, deferred one microtask so
 * callers can finish synchronous wiring (middleware installation) first.
 */
export class Client implements Handle {
  private readonly unary: UnaryClient;
  private readonly tokenless?: UnaryClient;
  private readonly address: string;
  private readonly config: Config;
  private readonly retry: breaker.Config;
  private readonly heartbeatInterval: TimeSpan;
  private readonly deniedStreamProbeAfter: number;
  private readonly stream?: ClientParams["stream"];
  private readonly onInternalError: (error: Error) => void;
  private readonly onWarning: (message: string) => void;
  private readonly observer = new observe.Observer<Status>();
  private readonly notifier = new sync.Notifier();
  private readonly loop: Promise<void>;
  private current: Status;
  private mode: Mode = "checking";
  private closed = false;
  private attempts = 0;
  private generation = 0;
  private probeCountdown = 0;
  private brk: breaker.Breaker | null = null;
  private replay = NO_REPLAY;
  private versionWarned = false;
  // The Core this host last warned about clock skew with, or null when in sync.
  private skewedCluster: string | null = null;

  constructor({
    unary,
    tokenless,
    address,
    name,
    clientVersion = __VERSION__,
    escalateAfter = DEFAULT_ESCALATE_AFTER,
    clockSkewThreshold = TimeSpan.seconds(1),
    requiresStream = false,
    retry,
    heartbeatInterval = TimeSpan.seconds(30),
    deniedStreamProbeAfter = DEFAULT_DENIED_STREAM_PROBE_AFTER,
    stream,
    onInternalError = console.error,
    onWarning = console.warn,
  }: ClientParams) {
    this.unary = unary;
    this.tokenless = tokenless;
    this.address = address;
    this.config = {
      clientVersion,
      name,
      escalateAfter,
      clockSkewThreshold,
      requiresStream,
    };
    this.retry = { ...DEFAULT_RETRY, ...retry };
    this.heartbeatInterval = new TimeSpan(heartbeatInterval);
    this.deniedStreamProbeAfter = deniedStreamProbeAfter;
    this.stream = stream;
    this.onInternalError = onInternalError;
    this.onWarning = (message) => {
      try {
        onWarning(message);
      } catch (err) {
        this.onInternalError(new Error("onWarning failed", { cause: err }));
      }
    };
    this.current = lifecycle.createInitialStatus(this.config);
    this.loop = this.run().catch((err: unknown) =>
      this.onInternalError(new InternalError("connectionCheck", { cause: err })),
    );
  }

  /** The current connection status. */
  get status(): Status {
    return this.current;
  }

  /** Subscribes to material status changes. Returns an unsubscribe destructor. */
  onChange(callback: (status: Status) => void): destructor.Destructor {
    return this.observer.onChange(callback);
  }

  /**
   * Resets the retry backoff and checks immediately. Auth errors are not cleared: those
   * rest until the user supplies new credentials.
   */
  retryNow(): void {
    this.dispatch({ type: "retry.requested" });
    this.wake();
  }

  /**
   * Resolves once the connection is usable: success, or warning when the cluster
   * refuses live updates. Rejects with the stored failure when it settles on an error
   * variant or is closed. An already-connected client resolves without waiting.
   * @throws {Error} if the timeout elapses first.
   */
  async connect(timeout?: CrudeTimeSpan): Promise<Status> {
    return await awaitConnected(this, timeout);
  }

  /**
   * Reports whether a request to target is safe to send again after the Core may have
   * received it, by the routes that the last answered check listed. A keyed route also
   * needs an idempotency key in params. Before the first answer, and against a Core
   * that lists no routes, it allows no request.
   */
  readonly replays = (target: string, params?: Record<string, string>): boolean => {
    const keyed = this.replay.routes.get(target);
    if (keyed == null) return false;
    return !keyed || hasIdempotencyKey(params);
  };

  /**
   * Reports whether a request to target that failed with error is safe to send again:
   * replays allows it, and the error leaves the outcome unknown or says that an earlier
   * create with the same key still runs.
   */
  readonly retries: Replayable = (target, error, params) =>
    (lost(error) || InProgressError.matches(error)) && this.replays(target, params);

  /**
   * Returns the largest request in bytes that the Core takes on target, by the last
   * answered check. Before the first answer, and against a Core that lists no large
   * routes, it is Freighter's `REQUEST_SIZE_LIMIT`.
   */
  readonly sizeLimit = (target: string): number =>
    this.replay.sizeLimits.get(target) ?? REQUEST_SIZE_LIMIT;

  /** Folds an outside fact into the connection status. */
  notify(event: FactEvent): void {
    this.dispatch(event);
    // The denied status reports the refusal, so it is not an internal error.
    if (event.type === "stream.denied")
      this.probeCountdown = this.deniedStreamProbeAfter;
    // a reopened stream may lead to a replaced cluster, and new credentials
    // deserve an immediate verdict: both check right away
    if (event.type === "stream.live" || event.type === "credentials.replaced")
      this.wake();
  }

  /**
   * Rejects unary requests instantly while the cluster is known unreachable or
   * unlicensed, instead of burning the transport's retry budget per call. A TLS
   * failure is the cause of the rejection, as it says what to fix. While a link is
   * down, its error is the rejection, as it names the Core that is off. The check,
   * session, and license targets are exempt so the connection can heal and a session
   * stays maintained.
   */
  middleware(): Middleware {
    const EXEMPT = [
      CHECK_ENDPOINT,
      ...auth.SESSION_ENDPOINTS,
      license.RETRIEVE_ENDPOINT,
      license.ACTIVATE_ENDPOINT,
      license.DEACTIVATE_ENDPOINT,
    ];
    return async (ctx, next) => {
      const { variant, details } = this.current;
      if (
        variant === "error" &&
        !EXEMPT.some((target) => ctx.target.endsWith(target))
      ) {
        if (details.reason === "unreachable") {
          if (details.error != null && LinkError.matches(details.error))
            throw details.error;
          throw new DisconnectedError(
            `Cannot reach Core at ${this.address}`,
            isTLSError(details.error) ? { cause: details.error } : undefined,
          );
        }
        if (details.reason === "unlicensed") throw details.error;
      }
      return await next(ctx);
    };
  }

  /** Stops the check loop and settles the status on disabled. Terminal. */
  async close(): Promise<void> {
    if (this.closed) return;
    this.dispatch({ type: "closed" });
    this.closed = true;
    this.notifier.notify();
    await this.loop;
  }

  /**
   * Folds the event into the status, notifies observers, and applies the
   * transition's side effects.
   */
  private dispatch(event: lifecycle.Event): void {
    if (this.closed) return;
    const prev = this.current;
    const [next, changed] = lifecycle.advance(prev, event, this.config);
    this.current = next;
    if (changed) this.observer.notify(next);
    // a new cluster at the connection's address voids everything learned from
    // the old one: drop cached state, then bring the stream back up
    if (
      prev.details.clusterKey !== "" &&
      next.details.clusterKey !== prev.details.clusterKey
    )
      void this.resetStream();
    this.setMode(modeFor(next));
  }

  /**
   * Drops everything cached from the replaced cluster, then brings the stream up. Never
   * rejects: it reports each failure as an internal error.
   */
  private async resetStream(): Promise<void> {
    try {
      await this.stream?.reset();
    } catch (err) {
      this.onInternalError(new InternalError("previousCore", { cause: err }));
      return;
    }
    // an unlicensed Core refuses the stream; the check after activation brings it up
    if (this.current.details.license !== "ok") return;
    try {
      await this.stream?.ensure();
    } catch (err) {
      // the auth observer or the transition into denied already reported it
      if (AuthError.matches(err)) return;
      this.onInternalError(new InternalError("liveUpdates", { cause: err }));
    }
  }

  /** Discards in-flight checks and wakes the loop for an immediate check. */
  private wake(): void {
    if (this.closed) return;
    this.generation += 1;
    this.attempts = 0;
    this.brk?.reset();
    this.notifier.notify();
  }

  private setMode(mode: Mode): void {
    if (this.closed || this.mode === mode) return;
    this.mode = mode;
    // in-flight checks were aimed at the state the old mode ran under; their
    // late results must not degrade the new one
    this.generation += 1;
    if (mode !== "checking") this.attempts = 0;
    this.brk?.reset();
    this.notifier.notify();
  }

  /**
   * Consumes this check's turn at re-demanding a dark stream, returning whether it gets
   * one. A denied stream probes on a slow cadence: every probe costs an open the
   * cluster refuses until an administrator changes the caller's policies. A stream
   * refused for the release of a linked Core gets none: the lifecycle lifts that denial
   * when the release can have changed.
   */
  private takeStreamProbe(): boolean {
    const { streamDenied, error } = this.current.details;
    if (!streamDenied) return true;
    if (LinkReleaseError.matches(error)) return false;
    if (this.probeCountdown > 0) {
      this.probeCountdown -= 1;
      return false;
    }
    this.probeCountdown = this.deniedStreamProbeAfter;
    return true;
  }

  /**
   * Runs one check. Returns whether the Core answered healthy and the connection
   * waits only on the change stream.
   */
  private async runCheck(): Promise<boolean> {
    const generation = this.generation;
    const prevKey = this.current.details.clusterKey;
    this.dispatch({ type: "check.started" });
    try {
      const { info, replay } = await sendCheck(this.unary, this.replay);
      if (generation !== this.generation || this.closed) return this.discardCheck();
      this.replay = replay;
      this.attempts = 0;
      this.dispatch({ type: "check.success", info });
      this.warn(this.current.details);
      const replaced = prevKey !== "" && info.clusterKey !== prevKey;
      // reachable but the stream is still dark: re-demand it, in case its own
      // retry budget was exhausted. Replacement already brings it up, and an
      // unlicensed Core refuses it.
      if (
        !replaced &&
        info.license === "ok" &&
        this.config.requiresStream &&
        !this.current.details.streamLive &&
        this.takeStreamProbe()
      )
        this.stream?.ensure().catch((err: unknown) => {
          // the auth observer or the transition into denied already reported it
          if (AuthError.matches(err) || isStreamRefusal(err)) return;
          this.onInternalError(new InternalError("liveUpdates", { cause: err }));
        });
      return this.current.variant === "loading";
    } catch (err) {
      if (generation !== this.generation || this.closed) return this.discardCheck();
      const info = await this.checkTokenless(err);
      if (generation !== this.generation || this.closed) return this.discardCheck();
      this.attempts += 1;
      this.dispatch({
        type: "check.failure",
        error: errors.fromUnknown(err),
        attempt: this.attempts,
        info,
      });
      // an incompatible Core answered, so its checks do not count toward escalation
      const { variant, details } = this.current;
      if (variant === "error" && details.reason === "incompatible") this.attempts = 0;
      return false;
    }
  }

  private discardCheck(): false {
    this.dispatch({ type: "check.discarded" });
    return false;
  }

  // A Core that answered with neither a network nor an auth error may be one whose
  // responses this client cannot parse.
  private async checkTokenless(err: unknown): Promise<Info | undefined> {
    if (this.tokenless == null || isConnectionError(err) || AuthError.matches(err))
      return undefined;
    try {
      return (await sendCheck(this.tokenless)).info;
    } catch {
      // the failed authenticated check already carries the error to report
      return undefined;
    }
  }

  private async run(): Promise<void> {
    // defer the first check so the caller can finish synchronous wiring
    // (middleware installation) after construction
    await Promise.resolve();
    const brk = new breaker.Breaker({
      ...this.retry,
      sleepFn: async (duration) => {
        this.dispatch({
          type: "retry.scheduled",
          attempt: this.attempts,
          nextAt: TimeStamp.now().add(duration),
        });
        await this.notifier.wait(duration);
      },
    });
    this.brk = brk;
    while (!this.closed)
      if (this.mode === "checking") {
        const awaitingStream = await this.runCheck();
        if (this.closed) return;
        if (this.mode !== "checking") continue;
        // a healthy Core with a dark stream backs off without using the budget
        if (await brk.wait({ exempt: awaitingStream })) continue;
        // finite budget exhausted: park until retryNow or a mode change
        this.dispatch({ type: "retry.exhausted" });
        if (this.closed) return;
        await this.notifier.wait(null);
        brk.reset();
      } else if (this.mode === "heartbeat") {
        await this.notifier.wait(this.heartbeatInterval);
        if (this.closed) return;
        if (this.mode === "heartbeat") await this.runCheck();
      } else await this.notifier.wait(null);
  }

  private warn({
    clusterKey,
    clockSkew,
    clockSkewExceeded,
    clientServerCompatible,
    clientVersion,
    nodeVersion,
  }: Status["details"]): void {
    if (clockSkewExceeded && this.skewedCluster !== clusterKey) {
      this.skewedCluster = clusterKey;
      const direction = clockSkew.valueOf() > 0n ? "ahead of" : "behind";
      this.onWarning(
        `Measured excessive clock skew between this host and the Synnax Core. ` +
          `This host is ${direction} the Synnax Core by approximately ` +
          `${clockSkew.abs().toString()}.`,
      );
    } else if (!clockSkewExceeded && this.skewedCluster != null) {
      this.skewedCluster = null;
      this.onWarning("The clock of this host is back in sync with the Synnax Core.");
    }
    if (clientServerCompatible || this.versionWarned) return;
    this.versionWarned = true;
    const clientIsNewer =
      nodeVersion == null || version.isNewer(clientVersion, nodeVersion);
    const toUpgrade = clientIsNewer ? "Core" : "client";
    this.onWarning(
      `The Synnax Core version ${nodeVersion != null ? `${nodeVersion} ` : ""}is too ` +
        `${clientIsNewer ? "old" : "new"} for client version ${clientVersion}.\n` +
        `  This may cause compatibility issues. We recommend updating the ${toUpgrade}. For more information, see\n` +
        `  https://docs.synnaxlabs.com/reference/client/troubleshooting#old-${toUpgrade.toLowerCase()}-version`,
    );
  }
}
