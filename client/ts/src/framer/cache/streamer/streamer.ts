// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { alamos } from "@synnaxlabs/alamos";
import {
  breaker,
  type CrudeTimeSpan,
  type destructor,
  errors,
  map,
  Rate,
  scheduler,
  type Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import type { join } from "@/framer/cache/join";
import { RECONNECTING, STREAMING, SUBSCRIBING } from "@/framer/cache/status";
import type { store as cacheStore } from "@/framer/cache/store";
import { clockTimes, heldTime } from "@/framer/frame";
import { isDefinitive } from "@/framer/retry";
import type { MissedHandler, Streamer } from "@/framer/streamer";
import { status } from "@/status";

/** Stream lifecycle hooks the streamer uses to track connection health. */
export interface Hooks {
  /** Called after every successful reconnect of the underlying stream. */
  onReopen: () => void;
  /** Called when the underlying stream fails and reconnection begins. */
  onDrop: (error: Error) => void;
  /** Called when the Core drops frames for the stream. The stream stays open. */
  onMissed: MissedHandler;
  /** Aborts when the streamer closes while this stream is current. A stream still
   * opening or retrying must stop. */
  signal: AbortSignal;
}

/** Opens the underlying frame stream, hardened against connection loss. */
export interface HardenedOpener {
  (
    config: {
      channels: channel.Key[];
      untimedKeys: channel.Key[];
      throttleRate: number;
    },
    hooks: Hooks,
  ): Promise<Streamer>;
}

/** Returns the time series that a frame holds for a clock. */
export type TimesOn = (clock: number) => Series[];

/**
 * Receives each frame of the shared stream: the series of each channel as the Core
 * streamed them, the stamps the frame holds for each series, and the time series it
 * holds for each clock. A frame with no series can bring the stamps of samples that an
 * earlier frame brought.
 */
export type FrameHandler = (
  frame: Map<channel.Key, Series[]>,
  timeOf: join.TimeOf,
  timesOn: TimesOn,
) => void;

/** Receives per-key data-plane status transitions for demanded channels. */
export type StatusHandler = (key: channel.Key, status: status.Status) => void;

/**
 * A durable handle on streaming demand. Closing it releases the demand; until then
 * the streamer owns converging the underlying stream to it.
 */
export interface Demand {
  /** Releases the demand. */
  close: () => void;
  /** @returns the current data-plane status for the given key. */
  status: (key: channel.Key) => status.Status;
  /** Registers a handler for status transitions on the demand's keys. */
  onStatusChange: (handler: StatusHandler) => destructor.Destructor;
  /**
   * Registers a handler that runs when frames may be lost: when the stream drops, or
   * when the Core misses frames of a stored channel of the demand.
   */
  onDrop: (handler: () => void) => destructor.Destructor;
}

/** Options for {@link Streamer.demand}. */
export interface DemandOptions {
  /**
   * Streams the keys with no time, as a display that shows only values needs them. A
   * key streams with no time only while every demand that holds it sets this.
   */
  untimed?: boolean;
}

interface Entry {
  handler: FrameHandler;
  keys: Set<channel.Key>;
  untimed: boolean;
  statusHandlers: Set<StatusHandler>;
  dropHandlers: Set<() => void>;
  removed: boolean;
}

// Waits for the stream to ack a set of keys.
interface AckWaiter {
  keys: channel.Key[];
  resolve: () => void;
  reject: (e: Error) => void;
}

export interface MultiplexedProps {
  store: cacheStore.Store;
  /** Joins the stream's frames to the raw blocks of joined channels. */
  joins: join.Joins;
  /** Receives the clocks of the joins that wait for a catch-up read. */
  onWait: (clocks: Set<number>) => void;
  openStreamer: HardenedOpener;
  instrumentation?: alamos.Instrumentation;
  /**
   * How long the keys of a released demand stay on the stream, damping churn from rapid
   * release and demand cycles.
   * @default TimeSpan.seconds(5)
   */
  removalDelay?: CrudeTimeSpan;
  /** Retry behavior for stream open and update failures. */
  breaker?: breaker.Config;
}

// Limits stream updates to one per interval while demand keeps changing.
const RECONCILE_INTERVAL = TimeSpan.milliseconds(100);

// Limits the reads that misses start to one round per interval while the Core keeps
// dropping frames.
const MISSED_INTERVAL = TimeSpan.seconds(1);

const THROTTLE_RATE = Rate.hz(60).valueOf();

// Merges two lost ranges. The zero range marks lost samples of unknown time, so it
// absorbs any other.
const mergeLost = (a: TimeRange, b: TimeRange): TimeRange =>
  a.isZero || b.isZero ? TimeRange.ZERO : TimeRange.merge(a, b);

/**
 * Multiplexes durable stream demands onto one shared frame stream. Demand registration
 * is synchronous and cannot fail per key; all convergence work surfaces as per-key
 * statuses instead of thrown errors.
 */
export class Multiplexed {
  private readonly props: Required<
    Omit<MultiplexedProps, "removalDelay" | "breaker" | "instrumentation">
  > &
    Pick<MultiplexedProps, "instrumentation"> & {
      removalDelay: TimeSpan;
    };

  // Serializes stream open, update, and close against each other. An open or update
  // retries while holding it, so close() interrupts them before acquiring it.
  private readonly connMu = sync.createMutex({ closed: false });
  // Belongs to the current stream, so a retired stream's abort listener is collected
  // with it.
  private streamAbort: AbortController | null = null;
  private readonly breaker: breaker.Breaker;
  private readonly entries = new Set<Entry>();
  // Indexes entries by key, so a status change visits only the entries of its key.
  private readonly entriesByKey = new Map<channel.Key, Set<Entry>>();
  private readonly statuses = new Map<channel.Key, status.Status>();
  private readonly scheduleReconcile = scheduler.throttle(() => {
    void this.reconcile();
  }, RECONCILE_INTERVAL);
  // The span of each stored channel that markers outdated, kept until the throttled
  // outdate runs.
  private missed = new Map<channel.Key, TimeRange>();
  private readonly scheduleOutdate = scheduler.throttle(() => {
    this.outdateMissed();
  }, MISSED_INTERVAL);
  private readonly removalTimers = new Set<ReturnType<typeof setTimeout>>();
  private runLoop: Promise<void> | null = null;
  private streamer: Streamer | null = null;
  // The key set last accepted by the stream. Kept separately from the streamer so a
  // mid-reconnect streamer cannot be consulted for it.
  private sentKeys = new Set<channel.Key>();
  // The keys among sentKeys that the stream sends with no time.
  private sentUntimed = new Set<channel.Key>();
  // outdated is true from a stream drop until a stream opens again.
  private outdated = false;
  // Keys the Core rejected on their own, with the rejection. They stay off the stream
  // so the rest of it keeps flowing.
  private readonly rejected = new Map<channel.Key, Error>();
  // Keys held back while a rejection of several new keys is narrowed down. One returns
  // to the stream per successful reconcile.
  private deferred: channel.Key[] = [];
  // The keys the current stream acked. A drop clears them until the stream reopens.
  private acked = new Set<channel.Key>();
  private readonly ackWaiters = new Set<AckWaiter>();
  // Counts the calls of renewUnit for each key that the stream did not renew yet.
  private readonly renewals = new Map<channel.Key, number>();

  constructor(props: MultiplexedProps) {
    const {
      store,
      joins,
      onWait,
      openStreamer,
      instrumentation,
      removalDelay = TimeSpan.seconds(5),
    } = props;
    this.props = {
      instrumentation,
      store,
      joins,
      onWait,
      openStreamer,
      removalDelay: new TimeSpan(removalDelay),
    };
    const {
      maxRetries = Infinity,
      baseInterval = TimeSpan.milliseconds(250),
      maxInterval = TimeSpan.seconds(5),
      scale = 2,
      jitter = 0.25,
    } = props.breaker ?? {};
    this.breaker = new breaker.Breaker({
      maxRetries,
      baseInterval,
      maxInterval,
      scale,
      jitter,
    });
  }

  /**
   * Registers demand for the given keys, and passes each frame of the stream to the
   * handler. The stream converges to the new demand in the background.
   * @throws {UnexpectedError} if the streamer has been closed.
   */
  demand(
    keys: channel.Key[],
    handler: FrameHandler,
    { untimed = false }: DemandOptions = {},
  ): Demand {
    if (this.connMu.closed)
      throw new UnexpectedError("demand() called on a closed telemetry streamer");
    this.props.instrumentation?.L.debug("adding stream demand", { keys });
    const entry: Entry = {
      handler,
      keys: new Set(keys),
      untimed,
      statusHandlers: new Set(),
      dropHandlers: new Set(),
      removed: false,
    };
    this.entries.add(entry);
    keys.forEach((key) => {
      if (!this.statuses.has(key)) this.statuses.set(key, status.create(SUBSCRIBING));
      map.getOrInsert(this.entriesByKey, key, () => new Set()).add(entry);
    });
    this.scheduleReconcile();
    return {
      close: () => this.remove(entry),
      status: (key) => this.statuses.get(key) ?? status.create(SUBSCRIBING),
      onStatusChange: (statusHandler) => {
        entry.statusHandlers.add(statusHandler);
        return () => entry.statusHandlers.delete(statusHandler);
      },
      onDrop: (dropHandler) => {
        entry.dropHandlers.add(dropHandler);
        return () => entry.dropHandlers.delete(dropHandler);
      },
    };
  }

  /**
   * Streams the channel in the unit that it has now. The stream drops the samples of
   * the key, and does not count the key as acked, until the Core sends it in that unit.
   * Does nothing for a key with no demand.
   */
  renewUnit(key: channel.Key): void {
    if (this.connMu.closed || !this.entriesByKey.has(key)) return;
    this.renewals.set(key, (this.renewals.get(key) ?? 0) + 1);
    this.setAcked(this.acked);
    this.flushBuffers([key]);
    this.scheduleReconcile();
  }

  /**
   * Resolves when the stream carries the keys and the Core has acked them, so the
   * stream delivers every sample written after it resolves.
   * @param signal - Rejects the wait with its reason when it aborts.
   * @throws {UnexpectedError} if the streamer closes first.
   * @throws the Core's rejection of a key, if the stream leaves the key off.
   */
  async waitAcked(keys: channel.Key[], signal?: AbortSignal): Promise<void> {
    if (this.connMu.closed) throw new UnexpectedError("telemetry streamer is closed");
    signal?.throwIfAborted();
    await new Promise<void>((resolve, reject) => {
      const abort = (): void => {
        if (this.ackWaiters.delete(waiter)) reject(errors.fromUnknown(signal?.reason));
      };
      const waiter: AckWaiter = {
        keys,
        resolve: () => {
          signal?.removeEventListener("abort", abort);
          resolve();
        },
        reject: (e) => {
          signal?.removeEventListener("abort", abort);
          reject(e);
        },
      };
      signal?.addEventListener("abort", abort);
      this.ackWaiters.add(waiter);
      this.settleAckWaiters();
    });
  }

  private setAcked(keys: Set<channel.Key>): void {
    this.acked = keys.difference(this.renewals);
    this.props.store.setAcked(this.acked);
    this.settleAckWaiters();
  }

  private settleAckWaiters(): void {
    this.ackWaiters.forEach((w) => {
      const rejected = w.keys.find((k) => this.rejected.has(k));
      if (rejected != null) {
        this.ackWaiters.delete(w);
        return w.reject(this.rejected.get(rejected)!);
      }
      if (!w.keys.every((k) => this.acked.has(k))) return;
      this.ackWaiters.delete(w);
      w.resolve();
    });
  }

  async close(): Promise<void> {
    const { instrumentation: ins } = this.props;
    const closed = new UnexpectedError("telemetry streamer is closed");
    this.ackWaiters.forEach((w) => w.reject(closed));
    this.ackWaiters.clear();
    this.scheduleReconcile.cancel();
    this.scheduleOutdate.cancel();
    this.removalTimers.forEach(clearTimeout);
    this.removalTimers.clear();
    this.connMu.closed = true;
    this.streamAbort?.abort();
    await this.connMu.runExclusive(async () => {
      try {
        await this.releaseStream();
      } catch (e) {
        ins?.L.error("failed to close streamer", { error: e });
      }
    });
  }

  private async releaseStream(): Promise<void> {
    this.setAcked(new Set());
    const prev = this.streamer;
    const prevLoop = this.runLoop;
    this.streamer = null;
    this.runLoop = null;
    this.streamAbort = null;
    prev?.close();
    if (prevLoop != null) await prevLoop;
  }

  private remove(entry: Entry): void {
    if (entry.removed) return;
    entry.removed = true;
    const timer = setTimeout(() => {
      this.removalTimers.delete(timer);
      this.entries.delete(entry);
      entry.keys.forEach((key) => {
        const entries = this.entriesByKey.get(key)!;
        entries.delete(entry);
        if (entries.size === 0) this.entriesByKey.delete(key);
      });
      this.scheduleReconcile();
    }, this.props.removalDelay.milliseconds);
    this.removalTimers.add(timer);
  }

  // Retries skip the update interval, so narrowing a rejected key runs at the pace of
  // the Core.
  private reconcileNow(): void {
    this.scheduleReconcile();
    this.scheduleReconcile.flush();
  }

  /** @returns the union of keys across all entries, including those pending
   * removal, so the stream lags demand only by the removal delay. */
  private demandedKeys(): Set<channel.Key> {
    return new Set(this.entriesByKey.keys());
  }

  /** @returns the demanded keys the stream should carry now. */
  private desiredKeys(): Set<channel.Key> {
    const demanded = this.demandedKeys();
    this.rejected.forEach((_, k) => {
      if (!demanded.has(k)) this.rejected.delete(k);
    });
    this.deferred = this.deferred.filter((k) => demanded.has(k));
    return demanded.difference(this.rejected).difference(new Set(this.deferred));
  }

  /** @returns the keys of desired that every demand holding them streams untimed. */
  private untimedKeys(desired: Set<channel.Key>): Set<channel.Key> {
    const untimed = new Set<channel.Key>();
    desired.forEach((key) => {
      const entries = this.entriesByKey.get(key);
      if (entries != null && [...entries.values()].every((e) => e.untimed))
        untimed.add(key);
    });
    return untimed;
  }

  private setStatus(key: channel.Key, crude: status.Crude): void {
    const prev = this.statuses.get(key);
    if (prev?.variant === crude.variant && prev?.message === crude.message) return;
    const next = status.create(crude);
    this.statuses.set(key, next);
    this.entriesByKey.get(key)?.forEach((e) => {
      if (e.removed) return;
      e.statusHandlers.forEach((handler) => {
        try {
          handler(key, next);
        } catch (err) {
          this.logFailure("status handler failed", err);
        }
      });
    });
  }

  // Closes the open blocks of the keys, so reads fetch the span the stream will not
  // deliver.
  private flushBuffers(keys: Iterable<channel.Key>): void {
    const { joins, onWait } = this.props;
    for (const key of keys) onWait(joins.flush(key));
  }

  // Frames may drop until a stream opens again.
  private drop(): void {
    this.outdated = true;
    this.entries.forEach((e) => this.runDropHandlers(e));
  }

  private runDropHandlers(e: Entry): void {
    if (e.removed) return;
    e.dropHandlers.forEach((handler) => {
      try {
        handler();
      } catch (err) {
        this.logFailure("drop handler failed", err);
      }
    });
  }

  // Records the span a marker outdates for each streamed channel that the Core stores:
  // the time range of the lost samples of its clock's channels, or from the start of
  // its open block on when the range is zero or the Core sent none. A dropped frame
  // holds the samples of every channel of a clock, so they take one span, by the clock
  // of their streamed series. The open block is read now, since the stream can move to
  // the next block before the throttled outdate runs.
  private recordMiss(ranges?: Map<channel.Key, TimeRange>): void {
    const { store } = this.props;
    const byClock = new Map<number, TimeRange>();
    ranges?.forEach((tr, key) => {
      const clock = store.clock(key) ?? key;
      const held = byClock.get(clock);
      byClock.set(clock, held == null ? tr : mergeLost(held, tr));
    });
    for (const key of this.sentKeys) {
      if (!store.stored(key)) continue;
      let tr = byClock.get(store.clock(key) ?? key);
      if (ranges != null && tr == null) continue;
      if (tr == null || tr.isZero) {
        const start = store.open(key)?.range.start;
        if (start == null) continue;
        tr = new TimeRange(start, TimeStamp.MAX);
      }
      const held = this.missed.get(key);
      this.missed.set(key, held == null ? tr : TimeRange.merge(held, tr));
    }
    this.scheduleOutdate();
  }

  // Outdates the span that markers recorded for each stored channel, since the dropped
  // frames can hold its samples. Dropped history signals can name closed data of any
  // channel, so a sealed block stays valid only until the stale threshold, or until a
  // reader releases it when it is held. Virtual channels keep their held samples, since
  // the Core stores none to read again.
  private outdateMissed(): void {
    const { joins, store, onWait } = this.props;
    store.restartSignals();
    const missed = this.missed;
    this.missed = new Map();
    // The joins wake once every span is applied, so no catch-up round takes its waits
    // between the spans of one clock's channels.
    const waiting = new Set<number>();
    for (const [key, tr] of missed)
      joins.invalidate(key, tr, true).forEach((clock) => waiting.add(clock));
    onWait(waiting);
    // A latest reader reads the samples after its newest one again on a drop, which
    // also reaches a stored channel that has no open block.
    this.entries.forEach((e) => {
      if ([...e.keys].some((k) => this.sentKeys.has(k) && store.stored(k)))
        this.runDropHandlers(e);
    });
  }

  // Drops every cached block once a stream opens after a drop, since the drop can miss
  // history changes that outdate them.
  private refresh(): void {
    if (!this.outdated) return;
    this.outdated = false;
    this.props.onWait(this.props.joins.invalidate());
  }

  private async reconcile(): Promise<void> {
    const { instrumentation: ins } = this.props;
    let retry = false;
    await this.connMu.runExclusive(async () => {
      if (this.connMu.closed) return;
      const desired = this.desiredKeys();
      const untimed = this.untimedKeys(desired);
      const arrKeys = Array.from(desired);
      const untimedKeys = Array.from(untimed);
      const fresh = arrKeys.filter((k) => !this.sentKeys.has(k));
      const renewals = new Map(this.renewals);
      const renewedUnits = arrKeys.filter((k) => renewals.has(k));
      try {
        if (desired.size === 0) {
          const removed = this.sentKeys;
          this.sentKeys = new Set();
          this.sentUntimed = new Set();
          this.pruneStatuses();
          await this.releaseStream();
          this.flushBuffers(removed);
          this.breaker.reset();
          ins?.L.info("streamer closed, no keys to stream");
          this.releaseDeferred();
          return;
        }
        if (
          this.streamer != null &&
          desired.size === this.sentKeys.size &&
          desired.isSubsetOf(this.sentKeys) &&
          untimed.size === this.sentUntimed.size &&
          untimed.isSubsetOf(this.sentUntimed) &&
          renewedUnits.length === 0
        )
          return this.releaseDeferred();
        const removed = Array.from(this.sentKeys).filter((k) => !desired.has(k));
        if (this.streamer == null) {
          ins?.L.info("creating new streamer", { keys: arrKeys });
          this.streamAbort = new AbortController();
          const streamer = await this.props.openStreamer(
            { channels: arrKeys, untimedKeys, throttleRate: THROTTLE_RATE },
            {
              signal: this.streamAbort.signal,
              // The reopened stream acked its keys when it opened.
              onReopen: () => {
                this.refresh();
                this.setAcked(new Set(this.sentKeys));
                this.sentKeys.forEach((key) => this.setStatus(key, STREAMING));
              },
              onDrop: () => {
                this.setAcked(new Set());
                this.flushBuffers(this.sentKeys);
                this.drop();
                this.sentKeys.forEach((key) => this.setStatus(key, RECONNECTING));
              },
              onMissed: (ranges) => this.recordMiss(ranges),
            },
          );
          this.streamer = streamer;
          this.refresh();
          this.runLoop = this.run(streamer);
        } else {
          ins?.L.debug("updating streamer", () => ({
            prev: Array.from(this.sentKeys),
            next: arrKeys,
          }));
          // A key that now needs its time is not acked until the update that sends
          // its time is.
          const timed = Array.from(this.sentUntimed).filter((k) => !untimed.has(k));
          if (timed.length > 0)
            this.setAcked(
              new Set(Array.from(this.acked).filter((k) => !timed.includes(k))),
            );
          await this.streamer.update(arrKeys, {
            waitForAck: true,
            untimedKeys,
            renewedUnits,
          });
        }
        // A unit that changed again since is renewed again.
        renewals.forEach((count, key) => {
          if (this.renewals.get(key) === count) this.renewals.delete(key);
          else this.scheduleReconcile();
        });
        this.sentKeys = desired;
        this.sentUntimed = untimed;
        this.setAcked(new Set(desired));
        this.flushBuffers(removed);
        // Existing keys keep their status so a demand change cannot clear a per-key
        // error.
        fresh.forEach((key) => this.setStatus(key, STREAMING));
        this.pruneStatuses();
        this.breaker.reset();
        this.releaseDeferred();
      } catch (e) {
        // close() ends the stream under an open or update, so its failure is expected.
        if (this.connMu.closed) return;
        ins?.L.error("failed to update streamer", { error: e });
        const failure = status.fromException(e, "Failed to stream channel");
        if (isDefinitive(e)) {
          // Retry with one of the new keys, and return the rest one at a time, until
          // the culprit fails alone.
          if (fresh.length > 1) {
            this.deferred.push(...fresh.slice(1));
            this.reconcileNow();
            return;
          }
          let sentPass: boolean;
          try {
            sentPass = await this.sentKeysPass();
          } catch (err) {
            if (this.connMu.closed) return;
            ins?.L.error("failed to update streamer", { error: err });
            retry = true;
            return;
          }
          if (fresh.length === 1 && sentPass) {
            this.rejected.set(fresh[0], errors.fromUnknown(e));
            this.setStatus(fresh[0], failure);
            this.settleAckWaiters();
            this.releaseDeferred();
            return;
          }
          // A key the stream carries caused the rejection, as when its channel was
          // deleted, so every key narrows again on a new stream.
          if (!sentPass) {
            await this.releaseStream();
            this.endStream();
            return;
          }
        }
        desired.forEach((key) => {
          if (!this.sentKeys.has(key)) this.setStatus(key, failure);
        });
        retry = true;
      }
    });
    if (!retry || this.connMu.closed) return;
    if (await this.breaker.wait()) this.reconcileNow();
  }

  // Returns one held-back key to the stream. Every reconcile that does not defer keys
  // calls it, so narrowing a rejection always runs to completion.
  private releaseDeferred(): void {
    if (this.deferred.length === 0) return;
    this.deferred.shift();
    this.reconcileNow();
  }

  // Logs a failure even with no instrumentation, so it is never lost.
  private logFailure(msg: string, error: unknown): void {
    const { instrumentation } = this.props;
    if (instrumentation == null) console.error(msg, error);
    else instrumentation.L.error(msg, { error }, true);
  }

  // Keeps statuses for demanded keys, so a rejected key keeps its error.
  private pruneStatuses(): void {
    const demanded = this.demandedKeys();
    this.statuses.forEach((_, key) => {
      if (!demanded.has(key)) this.statuses.delete(key);
    });
  }

  private async run(streamer: Streamer): Promise<void> {
    const { joins, onWait } = this.props;
    try {
      for await (const frame of streamer) {
        // Group series by key in one pass; per-key get() scans the whole frame.
        const grouped: Map<channel.Key, Series[]> = new Map();
        frame.forEach((k, s) => {
          if (this.renewals.has(k as channel.Key)) return;
          map.getOrInsert(grouped, k as channel.Key, () => []).push(s);
        });
        const timeOf = (s: Series): Series | undefined => heldTime(frame, s);
        const timesOn = (clock: number): Series[] => clockTimes(frame, clock);
        onWait(joins.write(grouped, timeOf));
        grouped.forEach((_, k) => this.setStatus(k, STREAMING));
        this.entries.forEach((e) => {
          if (e.removed) return;
          try {
            e.handler(grouped, timeOf, timesOn);
          } catch (err) {
            this.logFailure("stream handler failed", err);
          }
        });
      }
    } catch (e) {
      this.logFailure("streamer run loop failed", e);
    } finally {
      // A loop that ends while demand remains is an outage, not a shutdown.
      if (!this.connMu.closed && this.streamer === streamer) {
        this.streamer = null;
        this.runLoop = null;
        this.streamAbort = null;
        this.setAcked(new Set());
        this.endStream();
      }
    }
  }

  // Marks the keys of a stream that ended while demand remains as lost, and opens a new
  // stream with every demanded key.
  private endStream(): void {
    this.flushBuffers(this.sentKeys);
    this.drop();
    this.sentKeys = new Set();
    this.sentUntimed = new Set();
    this.reconcileNow();
  }

  // Returns false when the Core rejects the keys the stream carries now. Throws any
  // other failure.
  private async sentKeysPass(): Promise<boolean> {
    if (this.streamer == null || this.sentKeys.size === 0) return true;
    try {
      await this.streamer.update(Array.from(this.sentKeys), {
        waitForAck: true,
        untimedKeys: Array.from(this.sentUntimed),
      });
      return true;
    } catch (e) {
      if (isDefinitive(e)) return false;
      throw errors.fromUnknown(e);
    }
  }
}
