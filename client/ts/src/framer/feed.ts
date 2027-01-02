// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  binary,
  type destructor,
  disposable,
  type Size,
  sync,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { NotFoundError, UnexpectedError } from "@/errors";
import { join } from "@/framer/cache/join";
import { reader } from "@/framer/cache/reader";
import { store } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { Handle } from "@/framer/cache/subscription";
import { tile } from "@/framer/cache/tile";
import { video } from "@/framer/cache/video";
import type { Frame } from "@/framer/frame";
import { HardenedStreamer } from "@/framer/hardened";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { StreamOpener } from "@/framer/streamer";
import type { SubscribeRequest, Subscription } from "@/framer/subscription";
import { historyChangeZ } from "@/framer/types.gen";

/**
 * Reads the newest count stored samples of each channel in the time range. The frame
 * holds the time of each clock that its series name, as a client read does. With
 * contiguous, the Core can number the samples of a calculation anew in the frame.
 */
export interface RemoteLatestReader {
  (
    keys: channel.Key[],
    count: number,
    tr: TimeRange,
    contiguous?: boolean,
  ): Promise<Frame>;
}

// The channel the Core publishes history changes on.
const HISTORY_CHANGE_CHANNEL = "sy_history_change";

// A read of the newest count samples of the channels in a time range, or of the oldest
// when earliest is true.
interface SampleQuery {
  keys: channel.Key[];
  count: number;
  tr: TimeRange;
  earliest: boolean;
  contiguous?: boolean;
}

/** Props for {@link Feed}, including the transport it reads and streams through. */
export interface FeedProps
  extends
    Pick<store.Props, "instrumentation">,
    Omit<reader.Props, "store">,
    Omit<
      cacheStreamer.MultiplexedProps,
      "store" | "joins" | "onWait" | "openStreamer"
    > {
  openStreamer: StreamOpener;
  readLatest: RemoteLatestReader;
  /**
   * Reads the oldest count stored samples of each channel in the time range. The frame
   * holds the time of each clock that its series name, as a client read does.
   */
  readEarliest: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  /**
   * The key of the Core node the client connects to, once known. History signals keep
   * the blocks of only the channels stored on it.
   * @default a node that is never known
   */
  node?: () => number | undefined;
  /**
   * Byte size the block cache evicts down to. Blocks a subscription serves and blocks
   * the stream writes into are never evicted.
   * @default Size.megabytes(128)
   */
  budget?: Size;
  /** Receives each failed reconnect attempt of the stream. Defaults to console.warn. */
  onRetry?: (error: Error) => void;
}

/** The part of {@link FeedProps} a caller sets. The client supplies the rest. */
export interface FeedOptions extends Omit<
  FeedProps,
  | "readRemote"
  | "retrieveChannels"
  | "openStreamer"
  | "readLatest"
  | "readEarliest"
  | "onRetry"
  | "node"
> {}

/**
 * Cached access to channel telemetry through subscriptions. Subscriptions share one
 * frame stream and batched historical reads, cached in raw and reduced blocks under one
 * byte budget. Each live video channel of a subscription has a stream of its own, and
 * recorded video has a cache of its own.
 */
export class Feed {
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implementAsync(this);
  }

  private readonly reader: reader.Reader;
  private readonly streamer: cacheStreamer.Multiplexed;
  private readonly tiles: tile.Reader;
  private readonly pairs: reader.Reduced;
  private readonly reduced: reader.Reduced;
  private readonly recordings: video.Recordings;
  private readonly store: store.Store;
  private readonly openStreamer: cacheStreamer.HardenedOpener;
  private readonly joins: join.Joins;
  private readonly joiner: join.Joiner;
  private readonly samples: reader.Shared<SampleQuery>;
  private readonly props: FeedProps;
  private readonly handles = new Set<Handle>();
  // listening is true once a subscription asked for the history changes, and signals
  // carries them once their channel is found.
  private listening = false;
  private signals: cacheStreamer.Demand | null = null;
  // late is true once a lookup of their channel failed, so handlers can miss changes.
  private late = false;
  // Ends the wait before a retry once the feed closes.
  private readonly closing = new sync.Notifier();
  private closed = false;

  constructor(props: FeedProps) {
    const {
      readRemote,
      retrieveChannels,
      openStreamer,
      budget,
      instrumentation,
      removalDelay,
      breaker,
      batchDebounce,
      fetchTimeout,
      now,
      onRetry,
      node,
    } = props;
    this.props = props;
    this.store = new store.Store({
      budget,
      instrumentation: instrumentation?.child("store"),
      now,
      node,
    });
    this.joins = new join.Joins(this.store);
    this.reader = new reader.Reader({
      readRemote,
      retrieveChannels,
      store: this.store,
      batchDebounce,
      fetchTimeout,
      now,
    });
    const reducedProps = { readRemote, batchDebounce, fetchTimeout };
    this.reduced = reader.createReduced(reducedProps);
    this.pairs = reader.createReduced({ ...reducedProps, paired: true });
    this.tiles = new tile.Reader({ reduced: this.pairs, store: this.store, now });
    this.recordings = new video.Recordings({
      readRemote,
      retrieveChannels,
      fetchTimeout,
      now,
      node,
      instrumentation: instrumentation?.child("recordings"),
    });
    // A history change, or a stream that can miss one, also outdates the recordings.
    this.store.onInvalidate((ch, tr) => this.recordings.store.invalidate(ch, tr));
    let dropped = false;
    this.openStreamer = async (config, { onReopen, onDrop, onMissed, signal }) => {
      const streamer = new HardenedStreamer(
        async (cfg) => {
          // The cache can miss the new unit of a channel that changed in an outage.
          if (dropped) {
            const lookups = channel.lookups(channel.paramsZ.parse(cfg.channels));
            await retrieveChannels(lookups, { refresh: true });
          }
          return await openStreamer(cfg);
        },
        { ...config, onMissed },
        {
          breaker,
          onReopen,
          onDrop: (error) => {
            dropped = true;
            onDrop(error);
          },
          onRetry,
        },
      );
      signal.addEventListener("abort", () => streamer.close());
      await streamer.start();
      return streamer;
    };
    this.streamer = new cacheStreamer.Multiplexed({
      store: this.store,
      joins: this.joins,
      onWait: (clocks) => this.joiner.wake(clocks),
      openStreamer: this.openStreamer,
      removalDelay,
      breaker,
      instrumentation: instrumentation?.child("streamer"),
    });
    this.joiner = new join.Joiner({
      joins: this.joins,
      reader: this.reader,
      streamer: this.streamer,
      now: this.now,
      breaker,
    });
    this.samples = new reader.Shared({
      batchDebounce,
      id: ({ earliest, contiguous = false, count, tr }) =>
        `${earliest}/${contiguous}/${count}/${tr.start.valueOf()}/${tr.end.valueOf()}`,
      read: async ({ earliest, contiguous, count, tr }, keys) =>
        earliest
          ? await props.readEarliest(keys, count, tr)
          : await props.readLatest(keys, count, tr, contiguous),
    });
  }

  private get now(): () => TimeStamp {
    return this.props.now ?? (() => TimeStamp.now());
  }

  /**
   * @returns the start of the oldest stored domain of the channels, or null when they
   * store no samples.
   * @throws {NotFoundError} if a channel does not exist.
   * @throws {AccessDeniedError} if the caller may not retrieve a channel.
   */
  async firstTime(keys: channel.Key[]): Promise<TimeStamp | null> {
    const frame = await this.props.readEarliest(keys, 1, TimeRange.MAX);
    const firsts = keys.flatMap((key) => {
      const series = frame.get(key);
      return series.series.length === 0 ? [] : [series.timeRange.start];
    });
    return firsts.length === 0 ? null : firsts.reduce((a, b) => TimeStamp.min(a, b));
  }

  /**
   * Subscribes to the channels of the request. The subscription reads and streams in
   * the background, and reports failures as statuses of its snapshots.
   * @throws {UnexpectedError} if the feed has been closed.
   * @throws {ValidationError} if the count of a points limit is below 1, that of a plot
   * limit is negative, or either is not finite.
   */
  subscribe(request: SubscribeRequest): Subscription {
    if (this.closed) throw new UnexpectedError("telemetry feed is closed");
    if (!this.listening) void this.listen();
    const handle: Handle = new Handle(
      {
        store: this.store,
        joins: this.joins,
        reader: this.reader,
        tiles: this.tiles,
        reduced: this.reduced,
        recordings: this.recordings,
        streamer: this.streamer,
        openStreamer: this.openStreamer,
        joiner: this.joiner,
        retrieveChannels: this.props.retrieveChannels,
        readLatest: async (keys, count, tr, contiguous) =>
          await this.samples.read({ keys, count, tr, earliest: false, contiguous }),
        readEarliest: async (keys, count, tr) =>
          await this.samples.read({ keys, count, tr, earliest: true }),
        now: this.now,
        breaker: this.props.breaker,
        onClose: () => this.handles.delete(handle),
        instrumentation: this.props.instrumentation?.child("subscription"),
      },
      request,
    );
    this.handles.add(handle);
    return handle;
  }

  /**
   * Calls handler when stored samples of the channel changed: a delete, a write before
   * its newest samples, a late commit, or a reconnect that can have missed one of them.
   * A late commit is one that a writer without auto commit makes more than a second
   * after its first sample. Other new samples at the end do not call handler.
   * @returns a destructor that removes the handler.
   * @throws {UnexpectedError} if the feed has been closed.
   */
  onHistoryChange(key: channel.Key, handler: () => void): destructor.Destructor {
    if (this.closed) throw new UnexpectedError("telemetry feed is closed");
    if (!this.listening) void this.listen();
    return this.store.onInvalidate((ch, _, missed) => {
      if (!missed && (ch == null || ch === key)) handler();
    });
  }

  // Streams the history changes, which drop the cached samples they name.
  private async listen(): Promise<void> {
    this.listening = true;
    const signal = await this.findSignalKey();
    if (signal == null || this.closed) return;
    this.store.setSignalKey(signal);
    this.signals = this.streamer.demand([signal], (frame) => {
      frame.get(signal)?.forEach((s) =>
        s
          .toStrings()
          .flatMap((str) => binary.JSON_CODEC.decodeString(str, historyChangeZ.array()))
          .forEach(({ key, timeRange, unitChanged }) => {
            if (unitChanged) void this.renewUnit(key);
            else this.joiner.wake(this.joins.invalidate(key, timeRange));
          }),
      );
    });
    if (!this.late) return;
    try {
      // The changes before the stream opened are lost, as in a reconnect.
      await this.streamer.waitAcked([signal]);
      this.joiner.wake(this.joins.invalidate());
    } catch (e) {
      if (this.closed) return;
      this.props.instrumentation?.L.warn("failed to stream history changes", {
        error: e,
      });
    }
  }

  // Reads and streams the channel in the unit that it has now. The change of its whole
  // history can arrive before the change of its record, so the record is read first, or
  // the next reads ask for the old unit.
  private async renewUnit(key: channel.Key): Promise<void> {
    try {
      await this.props.retrieveChannels([key], { refresh: true });
      this.streamer.renewUnit(key);
    } catch (e) {
      // The streamer reads the record again until it has it, except for a channel that
      // was deleted.
      if (!NotFoundError.matches(e)) this.streamer.renewUnit(key);
    }
    if (!this.closed) this.joiner.wake(this.joins.invalidate(key));
  }

  // Returns the key of the channel that carries the history changes. A failed lookup
  // tries again until the feed closes. After one that the Core refuses, it returns
  // null, fetched blocks expire, and the next subscription looks again.
  private async findSignalKey(): Promise<channel.Key | null> {
    const { retrieveChannels, instrumentation, breaker } = this.props;
    const brk = createBreaker(this.closing, breaker);
    while (!this.closed)
      try {
        const [{ key }] = await retrieveChannels([HISTORY_CHANGE_CHANNEL]);
        return key;
      } catch (e) {
        if (this.closed) return null;
        instrumentation?.L.warn("failed to find the history changes", { error: e });
        this.late = true;
        if (isDefinitive(e) || !(await brk.wait())) {
          this.listening = false;
          return null;
        }
      }
    return null;
  }

  /**
   * Closes the feed and every open subscription, releasing the stream and all cached
   * buffers. Closing a closed feed does nothing.
   */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.closing.notify();
    this.handles.forEach((h) => h.close());
    this.samples.close();
    this.joiner.close();
    this.signals?.close();
    this.signals = null;
    await this.streamer.close();
    await this.reader.close();
    this.reduced.close();
    this.pairs.close();
    await this.recordings.close();
    this.joins.close();
    this.store.close();
  }
}
