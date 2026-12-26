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
  scheduler,
  type Size,
  TimeRange,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { isConnectionError, UnexpectedError } from "@/errors";
import { join } from "@/framer/cache/join";
import { points } from "@/framer/cache/points";
import { reader } from "@/framer/cache/reader";
import { store } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { Handle } from "@/framer/cache/subscription";
import { tile } from "@/framer/cache/tile";
import { video } from "@/framer/cache/video";
import type { Frame } from "@/framer/frame";
import { HardenedStreamer } from "@/framer/hardened";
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

type SampleEntry = scheduler.BatcherEntry<SampleQuery, Frame>;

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
  private readonly ranges: points.Reader;
  private readonly recordings: video.Recordings;
  private readonly store: store.Store;
  private readonly openStreamer: cacheStreamer.HardenedOpener;
  private readonly joins: join.Joins;
  private readonly joiner: join.Joiner;
  private readonly samples: scheduler.Batcher<SampleQuery, Frame>;
  private readonly props: FeedProps;
  private readonly handles = new Set<Handle>();
  // listening is true once a subscription asked for the history changes, and signals
  // carries them once their channel is found.
  private listening = false;
  private signals: cacheStreamer.Demand | null = null;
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
    this.tiles = new tile.Reader({
      readRemote,
      store: this.store,
      batchDebounce,
      fetchTimeout,
      now,
    });
    this.ranges = new points.Reader({ readRemote, batchDebounce, fetchTimeout });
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
    this.openStreamer = async (config, { onReopen, onDrop, onMissed, signal }) => {
      const streamer = new HardenedStreamer(
        openStreamer,
        { ...config, onMissed },
        { breaker, onReopen, onDrop, onRetry },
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
    this.samples = new scheduler.Batcher({
      interval: batchDebounce ?? reader.DEFAULT_BATCH_DEBOUNCE,
      exec: async (entries) => {
        // Requests of one end, count, and range share one read.
        const groups = Map.groupBy(
          entries,
          ({ req: { earliest, contiguous = false, count, tr } }) =>
            `${earliest}/${contiguous}/${count}/${tr.start.valueOf()}/${tr.end.valueOf()}`,
        );
        await Promise.all(
          [...groups.values()].map(async (group) => await this.fetchSamples(group)),
        );
      },
    });
  }

  // Never throws: every outcome settles the entries, which share an end, a count, and a
  // range.
  private async fetchSamples(entries: SampleEntry[]): Promise<void> {
    const { earliest, contiguous, count, tr } = entries[0].req;
    try {
      const keys = unique.unique(entries.flatMap(({ req }) => req.keys));
      const frame = earliest
        ? await this.props.readEarliest(keys, count, tr)
        : await this.props.readLatest(keys, count, tr, contiguous);
      entries.forEach(({ resolve }) => resolve(frame));
    } catch (e) {
      const byKeys = Map.groupBy(entries, ({ req }) => req.keys.join());
      // One channel's error fails a read of several, so each request reads again alone
      // and gets its own result.
      if (byKeys.size > 1 && !isConnectionError(e))
        await Promise.all(
          [...byKeys.values()].map(async (group) => await this.fetchSamples(group)),
        );
      else entries.forEach(({ reject }) => reject(e));
    }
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
        ranges: this.ranges,
        recordings: this.recordings,
        streamer: this.streamer,
        openStreamer: this.openStreamer,
        joiner: this.joiner,
        retrieveChannels: this.props.retrieveChannels,
        readLatest: async (keys, count, tr, contiguous) =>
          await this.samples.enqueue({ keys, count, tr, earliest: false, contiguous }),
        readEarliest: async (keys, count, tr) =>
          await this.samples.enqueue({ keys, count, tr, earliest: true }),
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
   * its newest samples, or a reconnect that can have missed one of them. New samples at
   * the end do not call it.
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

  // Streams the history changes, which drop the cached samples they name. A failure to
  // find the channel leaves fetched blocks to expire, and the next subscription tries
  // again.
  private async listen(): Promise<void> {
    const { retrieveChannels, instrumentation } = this.props;
    this.listening = true;
    try {
      const [payload] = await retrieveChannels([HISTORY_CHANGE_CHANNEL]);
      if (this.closed) return;
      this.store.setSignalKey(payload.key);
      this.signals = this.streamer.demand([payload.key], (frame) => {
        frame.get(payload.key)?.forEach((s) =>
          s
            .toStrings()
            .flatMap((str) =>
              binary.JSON_CODEC.decodeString(str, historyChangeZ.array()),
            )
            .forEach(({ key, timeRange }) =>
              this.joiner.wake(this.joins.invalidate(key, timeRange)),
            ),
        );
      });
    } catch (e) {
      instrumentation?.L.warn("failed to stream history changes", { error: e });
      this.listening = false;
    }
  }

  /**
   * Closes the feed and every open subscription, releasing the stream and all cached
   * buffers. Closing a closed feed does nothing.
   */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.handles.forEach((h) => h.close());
    this.samples.close(new UnexpectedError("telemetry feed is closed"));
    this.joiner.close();
    this.signals?.close();
    this.signals = null;
    await this.streamer.close();
    await this.reader.close();
    this.tiles.close();
    this.ranges.close();
    await this.recordings.close();
    this.joins.close();
    this.store.close();
  }
}
