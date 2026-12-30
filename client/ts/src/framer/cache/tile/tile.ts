// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type Aggregation,
  map,
  MultiSeries,
  type Series,
  type TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import type { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import type { reader } from "@/framer/cache/reader";
import type { store as cacheStore } from "@/framer/cache/store";
import { type Frame, heldTime } from "@/framer/frame";

// Returns the time that the read brought for each series, reduced with it. Undefined
// when the read left a series untimed.
const timesOf = (frame: Frame, { series }: MultiSeries): MultiSeries | undefined => {
  const times = series.flatMap((s) => heldTime(frame, s) ?? []);
  return times.length === series.length ? new MultiSeries(times) : undefined;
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
}

export interface ReaderProps {
  /** Reads reduced ranges from the Core. */
  reduced: reader.Reduced;
  /** Caches finished tiles. */
  store: cacheStore.Store;
  /**
   * The current time, which stamps each tile when it is fetched.
   * @default TimeStamp.now
   */
  now?: () => TimeStamp;
}

/**
 * @returns true when the read of the range saw the channel's samples reach its end, so
 * the result misses no late sample.
 */
export const isSealed = ({ series }: Result, { end }: TimeRange): boolean =>
  series.series.some((s) => s.timeRange.end.afterEq(end));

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
    this.sealed = isSealed(result, range);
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

// A fetch of a tile, and the range it reads.
interface Pending {
  range: TimeRange;
  fetch: Promise<Result>;
}

/** Reads reduced tiles of channel data, caching each finished tile in the store. */
export class Reader {
  private readonly props: Required<ReaderProps>;
  // pending holds each tile's fetching reads by channel, keyed by tile request key.
  private readonly pending = new Map<string, Map<channel.Key, Pending>>();

  constructor({ now = () => TimeStamp.now(), ...props }: ReaderProps) {
    this.props = { ...props, now };
  }

  /**
   * Reads the tile, serving it from the cache when a fresh copy is there. When another
   * channel of the tile is being fetched, the read fetches the tile again with it, so
   * channels drawn as a pair share one group size.
   * @throws {UnexpectedError} if the reduced reader closes before the read lands.
   * @throws {Unreachable} if the read exceeds the deadline of the reduced reader.
   */
  async read(spec: Spec): Promise<Result> {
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
        // Samples written into the tile since it was cached can change its group size.
        if (!this.pending.has(tile)) return cached.result;
      }
    const reads = map.getOrInsert(this.pending, tile, () => new Map());
    const pending = reads.get(spec.key);
    if (pending != null) return await pending.fetch;
    const range = grid.tileRange(spec);
    const fetched = { range, fetch: this.readFresh(spec) };
    reads.set(spec.key, fetched);
    // An outdated fetch can miss late samples, so it is not cached.
    const current = (): boolean => this.pending.get(tile)?.get(spec.key) === fetched;
    try {
      const result = await fetched.fetch;
      if (current())
        store.set(key, new Tile(spec.key, range, result, this.props.now()));
      return result;
    } finally {
      if (current()) this.forget(tile, spec.key);
    }
  }

  /**
   * Makes later reads of the channel's tiles that miss late samples in tr fetch them
   * again. A fetch in flight still answers the reads that wait on it.
   */
  outdate(ch: channel.Key, tr: TimeRange): void {
    this.props.store.outdate(ch, tr);
    this.pending.forEach((reads, tile) => {
      if (reads.get(ch)?.range.overlapsWith(tr) === true) this.forget(tile, ch);
    });
  }

  private forget(tile: string, ch: channel.Key): void {
    const reads = this.pending.get(tile);
    reads?.delete(ch);
    if (reads?.size === 0) this.pending.delete(tile);
  }

  // Fetches the tile again while a history change over its span lands during the fetch,
  // since the fetch can hold samples from before the change.
  private async readFresh(spec: Spec): Promise<Result> {
    const { store, reduced } = this.props;
    const { key, pointLimit, aggregation } = spec;
    const range = grid.tileRange(spec);
    store.setTiled(key, range.end);
    for (;;) {
      let changed = false;
      const stopWatching = store.onInvalidate((ch, tr) => {
        if ((ch == null || ch === key) && tr.overlapsWith(range)) changed = true;
      });
      try {
        const frame = await reduced.read({
          keys: [key],
          range,
          pointLimit,
          aggregation,
        });
        if (changed) continue;
        const series = frame.get(key);
        return { series, time: timesOf(frame, series) };
      } finally {
        stopWatching();
      }
    }
  }
}
