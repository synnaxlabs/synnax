// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The query cache value-imports this module, so a runtime edge back into channel
// re-creates the import cycle this file exists to break. Runtime imports must stay on
// leaf modules (external packages, @/errors).

import { EOF } from "@synnaxlabs/freighter";
import {
  breaker,
  type destructor,
  disposable,
  errors,
  observe,
  sync,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import {
  AuthError,
  BusyError,
  ExpiredTokenError,
  InvalidTokenError,
  LicenseError,
  LinkReleaseError,
  PasswordChangedError,
  SessionEndedError,
  SessionRevokedError,
} from "@/errors";
import type { Frame } from "@/framer/frame";
import { isDefinitive } from "@/framer/retry";
import type {
  Streamer,
  StreamerConfig,
  StreamerUpdateOptions,
} from "@/framer/streamer";

type NormalizedStreamerConfig = Extract<StreamerConfig, { channels: unknown }>;

// Copies object configs: update() reassigns channels, and the caller's config must
// not observe that.
const normalizeConfig = (config: StreamerConfig): NormalizedStreamerConfig =>
  typeof config === "object" && !Array.isArray(config) && "channels" in config
    ? { ...config }
    : { channels: config };

/** Opens a stream of a {@link HardenedStreamer} with the channels that it has now. */
export type HardenedStreamOpener = (
  config: NormalizedStreamerConfig,
) => Promise<Streamer>;

/** Options for {@link HardenedStreamer}. */
export interface HardenedStreamerOptions {
  /**
   * Retry behavior for reconnect attempts. Defaults to retrying forever on capped,
   * jittered exponential backoff.
   */
  breaker?: breaker.Config;
  /**
   * Called after every successful reconnect (not the initial open). Frames may have
   * been dropped between the failure and the reopen.
   */
  onReopen?: () => void;
  /** Called when the stream fails and reconnection begins. */
  onDrop?: (error: Error) => void;
  /** Receives each failed reconnect attempt. Defaults to console.warn. */
  onRetry?: (error: Error) => void;
}

/**
 * A hardened streamer that automatically reconnects on failure.
 * This streamer wraps a regular streamer and adds automatic reconnection
 * logic when the connection is lost or errors occur.
 */
export class HardenedStreamer implements Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  private current: Streamer | null = null;
  private readonly breaker: breaker.Breaker;
  private readonly opener: HardenedStreamOpener;
  private readonly config: NormalizedStreamerConfig;
  private readonly onReopen?: () => void;
  private readonly onDrop?: (error: Error) => void;
  private readonly onRetry: (error: Error) => void;
  private readonly closeNotifier = new sync.Notifier();
  // A stream that outlives this span proves the incident over; a shorter
  // life keeps the reconnect backoff escalating.
  private readonly stableAfter: TimeSpan;
  private openedAt = TimeStamp.now();
  private closed = false;
  private reconnecting: Promise<void> | null = null;
  // unanswered is true from an update until the Core acks it or a new stream opens.
  private unanswered = false;
  // refusal is the last rejection of an update on the current stream.
  private refusal: Error | null = null;

  constructor(
    opener: HardenedStreamOpener,
    config: StreamerConfig,
    {
      breaker: breakerConfig = {},
      onReopen,
      onDrop,
      onRetry = console.warn,
    }: HardenedStreamerOptions = {},
  ) {
    this.opener = opener;
    this.config = normalizeConfig(config);
    const {
      maxRetries = Infinity,
      baseInterval = TimeSpan.seconds(1),
      // reconnect attempts are cheap: a low cap bounds how long a returned
      // cluster goes unnoticed while backoff is escalated
      maxInterval = TimeSpan.seconds(5),
      scale = 2,
      jitter = 0.25,
    } = breakerConfig;
    this.breaker = new breaker.Breaker({
      maxRetries,
      baseInterval,
      maxInterval,
      scale,
      jitter,
      // close() interrupts a pending backoff so a retired streamer's
      // reconnect loop ends promptly instead of sleeping through it
      sleepFn: async (duration) => {
        await this.closeNotifier.wait(duration);
      },
    });
    this.stableAfter = new TimeSpan(maxInterval);
    this.onReopen = onReopen;
    this.onDrop = onDrop;
    this.onRetry = onRetry;
  }

  /**
   * Opens a new hardened streamer with the given configuration.
   * @returns A promise that resolves to a new hardened streamer
   */
  static async open(
    opener: HardenedStreamOpener,
    config: StreamerConfig,
    options?: HardenedStreamerOptions,
  ): Promise<HardenedStreamer> {
    const h = new HardenedStreamer(opener, config, options);
    await h.start();
    return h;
  }

  /**
   * Opens the underlying stream, retrying connectivity failures under the breaker.
   * Call once after construction; {@link open} does both.
   * @throws the open failure when a retry cannot fix it or the breaker is exhausted.
   */
  async start(): Promise<void> {
    await this.runStreamer("start");
  }

  private async runStreamer(cause: "start" | "drop" | "refusal"): Promise<void> {
    // A long-lived stream that dropped is a fresh incident, and one that ended on a
    // refused update had a good connection: reconnect immediately. Another short-lived
    // one is a failing cycle (e.g. a server that accepts streams and instantly ends
    // them): keep backing off, or the loop dials hot.
    if (cause !== "start")
      if (
        cause === "refusal" ||
        TimeStamp.since(this.openedAt).greaterThan(this.stableAfter)
      )
        this.breaker.reset();
      else if (!(await this.breaker.wait())) throw new EOF();
    while (!this.closed)
      try {
        const next = await this.opener(this.config);
        // closed while the open was in flight: the fresh stream is already
        // retired and must not be handed to callers
        if (this.closed) {
          next.close();
          break;
        }
        this.current = next;
        this.openedAt = TimeStamp.now();
        this.unanswered = false;
        this.refusal = null;
        if (cause !== "start") this.onReopen?.();
        return;
      } catch (e) {
        this.current = null;
        if (this.closed) break;
        const err = errors.fromUnknown(e);
        // Retrying only fixes connectivity. Token errors are not definitive: the auth
        // middleware logs in again, and a busy Core checks the login later. Rejected
        // credentials and a revoked session last until new credentials are given, a
        // license refusal until activation, and a release refusal until an update.
        if (
          isDefinitive(err) ||
          (AuthError.matches(err) &&
            (!InvalidTokenError.matches(err) ||
              SessionRevokedError.matches(err) ||
              PasswordChangedError.matches(err)) &&
            !ExpiredTokenError.matches(err) &&
            !SessionEndedError.matches(err) &&
            !BusyError.matches(err)) ||
          LicenseError.matches(err) ||
          LinkReleaseError.matches(err)
        )
          throw err;
        if (!(await this.breaker.wait())) throw err;
        // close() interrupts the backoff above, so re-check: a retired
        // streamer's failed reconnect is expected, not a fault to report.
        if (this.closed) break;
        this.onRetry(new Error("failed to open streamer", { cause: e }));
      }
    throw new EOF();
  }

  private get wrapped(): Streamer {
    if (this.current == null) throw new Error("stream closed");
    return this.current;
  }

  // A failure during an in-flight reconnect joins it; a second run would open a
  // competing stream and leak the loser. A failure of a stream that another one already
  // replaced does nothing.
  private async reconnect(error: Error, failed: Streamer | null): Promise<void> {
    if (this.reconnecting == null && this.current === failed) {
      this.onDrop?.(error);
      this.current?.close();
      this.current = null;
      const cause = this.unanswered && isDefinitive(error) ? "refusal" : "drop";
      this.reconnecting = this.runStreamer(cause).finally(() => {
        this.reconnecting = null;
      });
    }
    await this.reconnecting;
  }

  async update(
    channels: channel.Params,
    options?: StreamerUpdateOptions,
  ): Promise<void> {
    if (this.closed) throw new EOF();
    const { current } = this;
    try {
      this.unanswered = true;
      await this.wrapped.update(channels, options);
    } catch (e) {
      if (this.closed) throw new EOF();
      const err = errors.fromUnknown(e);
      // A rejection of the keys recurs on every retry. The Core ends the stream with
      // it, so the stream reopens with the keys accepted before. Until then the ended
      // stream fails each update with the same error, which does not answer it.
      if (isDefinitive(err) && err !== this.refusal) {
        this.refusal = err;
        throw err;
      }
      // an EOF the client did not ask for is a drop, as in read
      await this.reconnect(err, current);
      return await this.update(channels, options);
    }
    // A stream that dropped right after the ack reopens with the keys from before.
    if (this.current !== current) return await this.update(channels, options);
    this.unanswered = false;
    this.config.channels = channels;
    this.config.untimedKeys = options?.untimedKeys;
  }

  async next(): Promise<IteratorResult<Frame>> {
    try {
      return { done: false, value: await this.read() };
    } catch (e) {
      if (EOF.matches(e)) return { done: true, value: undefined };
      throw errors.fromUnknown(e);
    }
  }

  async read(): Promise<Frame> {
    if (this.closed) throw new EOF();
    const { current } = this;
    try {
      return await this.wrapped.read();
    } catch (e) {
      if (this.closed) throw new EOF();
      // an EOF the client did not ask for is a drop: the server ended the
      // stream, so reconnect like any other failure
      await this.reconnect(errors.fromUnknown(e), current);
      return await this.read();
    }
  }

  /** Stops reconnecting and closes the stream. Idempotent; never throws. */
  close(): void {
    if (this.closed) return;
    this.closed = true;
    this.closeNotifier.notify();
    this.current?.close();
  }

  get keys(): channel.Key[] {
    return this.wrapped.keys;
  }

  [Symbol.asyncIterator](): AsyncIterator<Frame> {
    return this;
  }
}

type Transform<V> = (frame: Frame) => [V, true] | [V | null, false];

/**
 * Wraps a standard streamer to implement an observable interface for handling changes
 * to channel values through an onChange handler.
 */
export class ObservableStreamer<V = Frame> implements observe.Observable<V> {
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implementAsync(this);
  }

  private readonly observer = new observe.Observer<V>();
  private readonly streamer: Streamer;
  private readonly transform?: Transform<V>;
  private readonly closePromise: Promise<void>;
  private readonly onDead?: (error: Error) => void;
  private closeRequested = false;

  /**
   * Creates a new observable streamer.
   * @param transform - Maps each frame to a value, and returns false as the second
   * element to skip the frame. Omit to notify with each frame.
   * @param onDead - Called when the stream ends on a failure the wrapped streamer will
   * not recover from. No frames follow.
   */
  constructor(
    streamer: Streamer,
    transform?: Transform<V>,
    onDead?: (error: Error) => void,
  ) {
    this.streamer = streamer;
    this.transform = transform;
    this.onDead = onDead;
    // Nothing awaits closePromise until close(), so a failure would go unhandled.
    this.closePromise = this.stream().catch(console.error);
  }

  onChange(handler: observe.Handler<V>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  async update(channels: channel.Params): Promise<void> {
    await this.streamer.update(channels);
  }

  async close(): Promise<void> {
    this.closeRequested = true;
    this.streamer.close();
    await this.closePromise;
  }

  private async stream(): Promise<void> {
    try {
      for await (const frame of this.streamer) {
        if (this.transform == null) {
          this.observer.notify(frame as V);
          continue;
        }
        const [value, changed] = this.transform(frame);
        if (changed) this.observer.notify(value);
      }
    } catch (exc) {
      this.onDead?.(errors.fromUnknown(exc));
      return;
    }
    if (!this.closeRequested) this.onDead?.(new EOF());
  }
}
