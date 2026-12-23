// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import {
  type Aggregation,
  errors,
  MultiSeries,
  scheduler,
  type Series,
  sync,
  type TimeRange,
  TimeSpan,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import {
  AccessDeniedError,
  isConnectionError,
  NotFoundError,
  UnexpectedError,
} from "@/errors";
import type { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { reader } from "@/framer/cache/reader";
import type { store as cacheStore } from "@/framer/cache/store";
import type { Frame } from "@/framer/frame";

// Returns the time that the read brought for each series, reduced with it. The time is
// undefined when the read left a series untimed, and denial tells when the caller may
// not read it.
const timesOf = (
  frame: Frame,
  { series }: MultiSeries,
): Pick<Result, "time" | "denial"> => {
  try {
    return { time: new MultiSeries(series.map((s) => frame.time(s))) };
  } catch (e) {
    if (NotFoundError.matches(e)) return {};
    if (AccessDeniedError.matches(e)) return { denial: errors.fromUnknown(e) };
    throw errors.fromUnknown(e);
  }
};

/** Identifies one tile of one channel, reduced under a point limit. */
export interface Spec extends grid.Bounds {
  key: channel.Key;
  pointLimit: number;
  aggregation: Aggregation;
}

/** The reduced samples of one channel's tile. */
export interface Result {
  series: MultiSeries;
  /**
   * The time of each series, with the same length, reduced with the samples. Undefined
   * when the read brought no time for a series.
   */
  time?: MultiSeries;
  /** The refusal of the Core, when the caller may not read the time. */
  denial?: Error;
}

export interface ReaderProps {
  /** Reads reduced tiles from the Core. */
  readRemote: reader.Remote;
  /** Caches finished tiles. */
  store: cacheStore.Store;
  /**
   * Window in which tile reads with equal bounds and options merge into one request.
   * @default TimeSpan.milliseconds(50)
   */
  batchDebounce?: TimeSpan;
  /**
   * Deadline for a single remote fetch.
   * @default TimeSpan.seconds(30)
   */
  fetchTimeout?: TimeSpan;
  /**
   * The current time, which stamps each tile when it is fetched.
   * @default TimeStamp.now
   */
  now?: () => TimeStamp;
}

/**
 * A cached tile: one channel's reduced samples. Every series of a tile is shared: the
 * tiles of one read share their clock's time, and an index tile's time is its samples.
 */
class Tile implements block.Block {
  readonly bytes = 0;
  readonly shared: Series[];
  readonly sealed: boolean;
  pins = 0;

  constructor(
    readonly channel: channel.Key,
    readonly range: TimeRange,
    readonly result: Result,
    readonly fetchedAt: TimeStamp,
  ) {
    const { series, time } = result;
    this.shared = [...series.series, ...(time?.series ?? [])];
    this.sealed = series.series.some((s) => s.timeRange.end.afterEq(range.end));
  }

  get held(): boolean {
    return this.pins > 0;
  }
}

/** @returns true when the tile is cut short at either end, which keeps it uncached. */
export const isCut = ({ start, end }: Spec): boolean => start != null || end != null;

/**
 * @returns the store key of the tile. A tile cut short at either end is never cached.
 */
export const storeKey = ({ key, level, tile, pointLimit, aggregation }: Spec): string =>
  `${key}/${level}/${tile}/${pointLimit}/${aggregation}`;

/**
 * @returns a key for the time range and reduction of the tile's read. Specs with equal
 * keys differ at most in channel, so their reads share one request.
 */
export const requestKey = (spec: Spec): string => {
  const { level, tile, pointLimit, aggregation, start, end } = spec;
  return [level, tile, pointLimit, aggregation, start?.valueOf(), end?.valueOf()].join(
    "/",
  );
};

/** Reads reduced tiles of channel data, caching each finished tile in the store. */
export class Reader {
  private readonly props: Required<Omit<ReaderProps, "batchDebounce">>;
  private readonly batcher: scheduler.Batcher<Spec, Result>;
  // pending holds each tile's fetching reads by channel, keyed by tile request key.
  private readonly pending = new Map<string, Map<channel.Key, Promise<Result>>>();
  private closed = false;

  constructor(props: ReaderProps) {
    const {
      readRemote,
      store,
      batchDebounce = reader.DEFAULT_BATCH_DEBOUNCE,
      fetchTimeout = TimeSpan.seconds(30),
      now = () => TimeStamp.now(),
    } = props;
    this.props = { readRemote, store, fetchTimeout, now };
    this.batcher = new scheduler.Batcher({
      interval: batchDebounce,
      exec: async (entries) => await this.batchRead(entries),
    });
  }

  /**
   * Reads the tile, serving it from the cache when a fresh copy is there. When another
   * channel of the tile is being fetched, the read fetches the tile again with it, so
   * channels drawn as a pair share one group size.
   * @throws {UnexpectedError} if the reader is closed while the read is pending.
   * @throws {Unreachable} if the fetch serving the read exceeds the fetch timeout.
   */
  async read(spec: Spec): Promise<Result> {
    if (this.closed) throw new UnexpectedError("tile reader is closed");
    if (isCut(spec)) return await this.readFresh(spec);
    const { store } = this.props;
    const key = storeKey(spec);
    const tile = requestKey(spec);
    const cached = store.get(key);
    if (cached != null && !(cached instanceof Tile))
      throw new UnexpectedError(`block ${key} is not a tile`);
    if (cached != null)
      if (store.expired(cached)) store.delete(key);
      else {
        // Reads made later in this task enter pending first.
        await Promise.resolve();
        if (this.closed) throw new UnexpectedError("tile reader is closed");
        // Samples written into the tile since it was cached can change its group size.
        if (!this.pending.has(tile)) return cached.result;
      }
    let reads = this.pending.get(tile);
    const pending = reads?.get(spec.key);
    if (pending != null) return await pending;
    if (reads == null) {
      reads = new Map();
      this.pending.set(tile, reads);
    }
    const fetched = this.readFresh(spec);
    reads.set(spec.key, fetched);
    try {
      const result = await fetched;
      // A caller that gets access to the time must not find a tile without it.
      if (!this.closed && result.denial == null)
        store.set(
          key,
          new Tile(spec.key, grid.tileRange(spec), result, this.props.now()),
        );
      return result;
    } finally {
      reads.delete(spec.key);
      if (reads.size === 0) this.pending.delete(tile);
    }
  }

  // Fetches the tile again while a history change over its span lands during the fetch,
  // since the fetch can hold samples from before the change.
  private async readFresh(spec: Spec): Promise<Result> {
    const span = grid.tileRange(spec);
    for (;;) {
      let changed = false;
      const stopWatching = this.props.store.onInvalidate((ch, tr) => {
        if ((ch == null || ch === spec.key) && tr.overlapsWith(span)) changed = true;
      });
      try {
        const result = await this.batcher.enqueue(spec);
        if (!changed) return result;
      } finally {
        stopWatching();
      }
    }
  }

  private async batchRead(
    entries: Array<scheduler.BatcherEntry<Spec, Result>>,
  ): Promise<void> {
    const groups = Map.groupBy(entries, (entry) => requestKey(entry.req));
    await Promise.all([...groups.values()].map(async (g) => await this.fetch(g)));
  }

  // Never throws: every outcome settles the group's entries.
  private async fetch(
    group: Array<scheduler.BatcherEntry<Spec, Result>>,
  ): Promise<void> {
    const spec = group[0].req;
    const keys = unique.unique(group.map(({ req }) => req.key));
    try {
      const results = await this.load(spec, keys);
      if (this.closed) return;
      group.forEach(({ req, resolve }) => resolve(results.get(req.key)!));
    } catch (err) {
      // One channel's error fails a read of several, so each reads again alone. The
      // channels that pass then read together, so a pair still shares one group size.
      const failures =
        keys.length > 1 && !isConnectionError(err)
          ? await this.findFailures(spec, keys)
          : new Map<channel.Key, unknown>();
      // Each further read leaves out at least one channel, so the reads always end.
      if (failures.size === 0) return group.forEach(({ reject }) => reject(err));
      const passed = group.filter(({ req, reject }) => {
        if (!failures.has(req.key)) return true;
        reject(failures.get(req.key));
        return false;
      });
      if (passed.length > 0 && !this.closed) await this.fetch(passed);
    }
  }

  // Reads each channel of the tile alone, and returns the error of each that fails.
  private async findFailures(
    spec: Spec,
    keys: channel.Key[],
  ): Promise<Map<channel.Key, unknown>> {
    const failures = new Map<channel.Key, unknown>();
    await Promise.all(
      keys.map(async (key) => {
        try {
          await this.load(spec, [key]);
        } catch (err) {
          failures.set(key, err);
        }
      }),
    );
    return failures;
  }

  // Reads the tile of each channel from the Core.
  private async load(
    spec: Spec,
    keys: channel.Key[],
  ): Promise<Map<channel.Key, Result>> {
    const { readRemote, fetchTimeout } = this.props;
    const tr = grid.tileRange(spec);
    const frame = await sync.withTimeout(
      readRemote(tr, keys, {
        variant: "limit",
        aggregation: spec.aggregation,
        pointLimit: spec.pointLimit,
      }),
      fetchTimeout,
      () =>
        new Unreachable({
          message: `tile read for ${tr.toString()} timed out after ${fetchTimeout.toString()}`,
        }),
    );
    return new Map(
      keys.map((key) => {
        const series = frame.get(key);
        return [key, { series, ...timesOf(frame, series) }];
      }),
    );
  }

  /**
   * Closes the reader, rejecting every pending read with an UnexpectedError. Fetch
   * results that arrive later are discarded.
   */
  close(): void {
    this.closed = true;
    this.batcher.close(new UnexpectedError("tile reader is closed"));
  }
}
