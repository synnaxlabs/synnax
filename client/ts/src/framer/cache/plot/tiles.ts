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
  type breaker,
  sync,
  TimeRange,
  TimeStamp,
} from "@synnaxlabs/x";

import type { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import type { ReadHooks } from "@/framer/cache/plot/neighbor";
import type { store as cacheStore } from "@/framer/cache/store";
import { tile as cacheTile } from "@/framer/cache/tile";
import { createBreaker, isDefinitive } from "@/framer/retry";

export interface Held extends cacheTile.Result {
  spec: cacheTile.Spec;
  // The cached tile, when the read cached one.
  block?: cacheBlock.Block;
  // True once a history change named the tile. It draws until it reads again.
  stale: boolean;
  // True once late samples landed in the tile. It draws until it reads again.
  late: boolean;
}

type ReadState = "reading" | "refreshing" | "waiting" | "rejected";

export interface TilesProps extends ReadHooks {
  reader: cacheTile.Reader;
  store: cacheStore.Store;
}

const positionsOf = (targets: cacheTile.Spec[]): Map<string, string> =>
  new Map(targets.map((t) => [grid.positionKey(t), cacheTile.requestKey(t)]));

/**
 * Holds the tiles of one plot and reads the missing ones. A held tile stands in for the
 * targets it covers until they land.
 */
export class Tiles {
  private readonly held = new Map<string, Held>();
  // reads holds the tiles that do not read again for now: those being read, failed ones
  // that wait out the breaker, and those that a definitive failure stopped. A tile that
  // reads again for late samples is refreshing.
  private readonly reads = new Map<string, ReadState>();
  private closed = false;
  private readonly notifier = new sync.Notifier();
  private readonly breaker: breaker.Breaker;

  constructor(private readonly props: TilesProps) {
    this.breaker = createBreaker(this.notifier, props.breaker);
  }

  /** True while a tile is being read, other than for late samples. */
  get pending(): boolean {
    return this.some("reading");
  }

  /**
   * True when the last held tile can miss late samples at its end. A gap in the tiles
   * before it is no such miss, since a late sample follows every stored one.
   */
  get open(): boolean {
    let last = TimeStamp.MIN;
    let open = false;
    for (const h of this.held.values()) {
      const { start, end } = grid.tileRange(h.spec);
      const range = new TimeRange(start, h.spec.end ?? end);
      if (range.end.before(last)) continue;
      const missing = !cacheTile.isSealed(h, range);
      open = range.end.after(last) ? missing : open && missing;
      last = range.end;
    }
    return open;
  }

  /** The end of the newest sample that a tile holds, or the minimum time for none. */
  get newestEnd(): TimeStamp {
    let newest = TimeStamp.MIN;
    for (const { series } of this.held.values())
      for (const { timeRange } of series.series)
        if (timeRange.end.after(newest)) newest = timeRange.end;
    return newest;
  }

  /** @returns true when every tile is held. */
  has(specs: cacheTile.Spec[]): boolean {
    return specs.every((spec) => this.held.has(cacheTile.requestKey(spec)));
  }

  /** @returns the cached blocks of the held tiles. */
  blocks(): cacheBlock.Block[] {
    return [...this.held.values()].flatMap(({ block }) => block ?? []);
  }

  /** Marks the held tiles that tr overlaps stale. */
  invalidate(tr: TimeRange): void {
    this.held.forEach((h) => {
      if (grid.tileRange(h.spec).overlapsWith(tr)) h.stale = true;
    });
  }

  /**
   * Lets the held tiles that miss late samples in tr read again.
   * @returns true while a tile is being read, since the read can miss them too.
   */
  outdate(tr: TimeRange): boolean {
    this.held.forEach((h) => {
      const range = grid.tileRange(h.spec);
      if (range.overlapsWith(tr) && !cacheTile.isSealed(h, range)) h.late = true;
    });
    return this.some("reading") || this.some("refreshing");
  }

  /** Lets the tiles that a definitive failure stopped read again. */
  reset(): void {
    this.release("rejected");
  }

  close(): void {
    this.closed = true;
    this.notifier.notify();
    this.held.clear();
  }

  /**
   * Reads each tile, except a fresh held one, one being read, and one whose reads are
   * held off.
   */
  request(specs: cacheTile.Spec[]): void {
    for (const spec of specs) {
      const key = cacheTile.requestKey(spec);
      const held = this.held.get(key);
      if (this.reads.has(key) || (held != null && !held.stale && !held.late)) continue;
      void this.read(key, spec, held?.stale === false ? "refreshing" : "reading");
    }
  }

  /**
   * @returns the held tiles that draw the targets, standing in for the missing ones. A
   * tile that ends after end never draws.
   */
  choose(targets: cacheTile.Spec[], end?: TimeStamp): Held[] {
    if (targets.length === 0) return [];
    const preferred = positionsOf(targets);
    const drawable = [...this.held.values()].filter(
      ({ spec }) => end == null || !grid.tileRange(spec).end.after(end),
    );
    return grid
      .choose(
        targets,
        drawable.map((t) => t.spec),
      )
      .map((p) => this.find(p, preferred, targets[0].aggregation, drawable)!);
  }

  /**
   * Releases every tile but those of keep, those of home, and the ones that stand in
   * for home until it arrives.
   */
  prune(keep: cacheTile.Spec[], home: cacheTile.Spec[]): void {
    const preferred = positionsOf(home);
    const keys = new Set(preferred.values());
    for (const spec of keep) keys.add(cacheTile.requestKey(spec));
    for (const t of home) {
      const found = this.find(t, preferred, t.aggregation);
      if (found != null) keys.add(cacheTile.requestKey(found.spec));
    }
    for (const key of this.held.keys()) if (!keys.has(key)) this.held.delete(key);
  }

  // Returns the held tile at the position: the target, then one of the aggregation,
  // then one of another.
  private find(
    p: grid.Position,
    preferred: Map<string, string>,
    aggregation: Aggregation,
    tiles: Iterable<Held> = this.held.values(),
  ): Held | undefined {
    const want = preferred.get(grid.positionKey(p));
    if (want != null) {
      const exact = this.held.get(want);
      if (exact != null) return exact;
    }
    let other: Held | undefined;
    for (const tile of tiles) {
      if (tile.spec.level !== p.level || tile.spec.tile !== p.tile) continue;
      if (tile.spec.aggregation === aggregation) return tile;
      other ??= tile;
    }
    return other;
  }

  // Reads the tile. A failed one waits out the breaker before it reads again, and a
  // definitive failure stops it until a reset.
  private async read(
    key: string,
    spec: cacheTile.Spec,
    state: "reading" | "refreshing",
  ): Promise<void> {
    const { reader, store, landed, failed, retry } = this.props;
    this.reads.set(key, state);
    try {
      const result = await reader.read(spec);
      if (this.closed) return;
      this.reads.delete(key);
      const block = cacheTile.isCut(spec)
        ? undefined
        : store.get(cacheTile.storeKey(spec));
      this.held.set(key, { spec, ...result, block, stale: false, late: false });
      this.breaker.reset();
      landed();
    } catch (e) {
      if (this.closed) return;
      const definitive = isDefinitive(e);
      // One wait of the breaker holds off every tile that fails during it.
      const wait = !definitive && !this.some("waiting");
      this.reads.set(key, definitive ? "rejected" : "waiting");
      failed(e, definitive);
      if (!wait || !(await this.breaker.wait()) || this.closed) return;
      this.release("waiting");
      retry();
    }
  }

  private some(state: ReadState): boolean {
    for (const s of this.reads.values()) if (s === state) return true;
    return false;
  }

  private release(state: "waiting" | "rejected"): void {
    this.reads.forEach((s, key) => {
      if (s === state) this.reads.delete(key);
    });
  }
}
