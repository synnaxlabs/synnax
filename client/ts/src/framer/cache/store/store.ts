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
  type destructor,
  map,
  MultiSeries,
  type Series,
  Size,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import { channel } from "@/channel";
import { UnexpectedError } from "@/errors";
import { block as cacheBlock } from "@/framer/cache/block";
import { dynamic } from "@/framer/cache/dynamic";
import { grid } from "@/framer/cache/grid";

export interface Props extends Partial<
  Pick<dynamic.Props, "dynamicBufferSize" | "now">
> {
  /**
   * Byte size the store evicts down to, least recently used first. Each block counts
   * its samples and a small fixed overhead. A held block is never evicted, so the store
   * can exceed the budget.
   * @default Size.megabytes(128)
   */
  budget?: Size;
  /**
   * How long a fetched block answers reads before it is fetched again, so that writes
   * into the past show up. A held block keeps answering.
   * @default TimeSpan.minutes(10)
   */
  staleThreshold?: TimeSpan;
  /**
   * About the most raw samples the store keeps of each streamed channel on a clock. A
   * channel keeps more while its samples since the commit point outnumber a quarter of
   * the limit.
   * @default 2 ** 17
   */
  liveSamples?: number;
  /**
   * The grid level of the raw blocks. A finer level lets a read of dense samples load
   * less time around the samples it needs.
   * @default cacheBlock.RAW_LEVEL
   */
  rawLevel?: number;
  /** Used for logging. */
  instrumentation?: alamos.Instrumentation;
  /**
   * The key of the Core node the client connects to, once known. History signals name
   * only the channels stored on it.
   */
  node?: () => number | undefined;
}

const DEFAULT_BUDGET = Size.megabytes(128);
const DEFAULT_STALE_THRESHOLD = TimeSpan.minutes(10);
const DEFAULT_LIVE_SAMPLES = 2 ** 17;

// Samples stamped this close to a fetch may commit after it answers, so a fetch never
// marks them as covered.
const COMMIT_MARGIN = TimeSpan.seconds(1);

// The margin of a calculated channel. A later input can still add, drop, or change an
// output for 1.5 s, and for 1.5 s more with each calculation that the channel reads
// through. The margin is proven for three levels of calculations.
const CALCULATION_COMMIT_MARGIN = COMMIT_MARGIN.add(TimeSpan.milliseconds(3 * 1500));

// ENTRY_OVERHEAD estimates the memory of a block apart from its samples, so that blocks
// with no samples count against the budget too.
const ENTRY_OVERHEAD = 256;

// Moves the samples of the buffer's leading series into the block as fetched ones.
const flushInto = (block: cacheBlock.Raw, buffer: dynamic.Dynamic): void => {
  const flushed = buffer.flush();
  if (flushed != null && flushed.length > 0) block.fill([flushed], block.coveredEnd);
};

// A cached block and the bytes it counted against the budget at its last set.
interface Entry {
  block: cacheBlock.Block;
  bytes: number;
}

// The stream's buffer of one channel, and the raw block it writes into.
interface Live {
  buffer: dynamic.Dynamic;
  block: cacheBlock.Raw | null;
}

// A sample of a clock: its stamp and its Core alignment.
interface Mark {
  time: TimeStamp;
  alignment: bigint;
}

// What the store knows of one channel, apart from its blocks.
interface ChannelState {
  handle?: string;
  // The node that stores the channel, once known. A virtual channel has none.
  leaseholder?: number;
  calculated: boolean;
  // True when the channel has no history to read.
  historyless: boolean;
  // The clock of the channel's newest series.
  clock?: number;
  // The tile of the newest raw block that held samples. It stays when the block leaves.
  newest: number;
  // Counts the changes to the series of the channel's raw blocks.
  epoch: number;
  // The newest end of a tile read whose span had passed when the read began.
  tiledTo: TimeStamp;
  // The newest streamed series, kept only for a channel with no stored samples.
  streamed: Series | null;
  live: Live | null;
}

// What the store knows of one clock.
interface ClockState {
  // The raw sample floor of a trimmed clock, and the floor before it.
  floor?: { start: Mark; kept?: Mark };
  // The end alignment of the newest append that trimmed the clock.
  trimmed?: bigint;
  // The channels whose raw blocks hold series or stamps of the clock.
  readonly channels: Set<channel.Key>;
  // True once a calculated channel had a series on the clock.
  calculation: boolean;
  // The raw tiles of a calculation clock whose blocks hold samples that history can
  // still change, and that it has not replaced.
  readonly provisionalTiles: Set<number>;
}

/** Where the raw samples of a streamed clock start, in every channel on it. */
export interface Floor {
  /** Raw samples draw from here on. */
  start: TimeStamp;
  /** The store keeps raw samples from here on, or from any time when undefined. */
  kept?: TimeStamp;
}

/**
 * Receives a span of a channel's history that changed, or of every channel's when the
 * channel is null. missed is true when the stream missed frames, not when history
 * changed.
 */
export type InvalidateHandler = (
  ch: channel.Key | null,
  tr: TimeRange,
  missed: boolean,
) => void;

/**
 * Caches blocks of channel samples under one byte budget. The least recently used block
 * leaves first. A block holds the series of every data type of its channel and tile,
 * so a type change keeps history. A join appends streamed samples to the raw block of
 * their time, which stays open until the stream moves past it. A sealed block stays
 * valid until a history change names it while the history signals stream. Other blocks
 * expire. Each clock has an alignment space of its own in a block, and a floor: a
 * streamed clock and the channels on it keep about liveSamples raw samples each, from
 * the floor of the clock on.
 */
export class Store {
  /** The grid level of the raw blocks. */
  readonly rawLevel: number;
  private readonly budget: number;
  private readonly staleThreshold: TimeSpan;
  private readonly dynamicBufferSize: number | TimeSpan;
  private readonly instrumentation?: alamos.Instrumentation;
  private readonly now: () => TimeStamp;
  private readonly node: () => number | undefined;
  // Map order is recency order: a get moves its entry to the end.
  private readonly entries = new Map<string, Entry>();
  private readonly channels = new Map<channel.Key, ChannelState>();
  private readonly clocks = new Map<number, ClockState>();
  private bytes = 0;
  // The count of blocks that hold each shared buffer.
  private readonly holders = new Map<ArrayBuffer, number>();
  private readonly liveSamples: number;
  private signalKey: channel.Key | null = null;
  // signalsSince is when the stream last acked the history signals, or null when it
  // does not carry them.
  private signalsSince: TimeStamp | null = null;
  private readonly invalidateHandlers = new Set<InvalidateHandler>();

  constructor({
    budget = DEFAULT_BUDGET,
    staleThreshold = DEFAULT_STALE_THRESHOLD,
    rawLevel = cacheBlock.RAW_LEVEL,
    dynamicBufferSize = grid.tileSpan(rawLevel),
    liveSamples = DEFAULT_LIVE_SAMPLES,
    instrumentation,
    now = () => TimeStamp.now(),
    node = () => undefined,
  }: Props = {}) {
    this.rawLevel = rawLevel;
    this.budget = budget.valueOf();
    this.staleThreshold = staleThreshold;
    this.dynamicBufferSize = dynamicBufferSize;
    this.liveSamples = liveSamples;
    this.instrumentation = instrumentation;
    this.now = now;
    this.node = node;
  }

  /**
   * @returns how long before now reads stop to trust the channel's history. A channel
   * whose clock is that of a calculation takes the margin of the calculation.
   */
  commitMargin(ch: channel.Key): TimeSpan {
    return this.channels.get(ch)?.calculated === true || channel.isCalculationClock(ch)
      ? CALCULATION_COMMIT_MARGIN
      : COMMIT_MARGIN;
  }

  /**
   * @returns the time up to which reads trust the channel's history. A sample after it
   * can still commit or change.
   */
  commitPoint(ch: channel.Key): TimeStamp {
    return this.now().sub(this.commitMargin(ch));
  }

  /** @returns the block cached under the key, marking it the most recently used. */
  get(key: string): cacheBlock.Block | undefined {
    const entry = this.entries.get(key);
    if (entry == null) return undefined;
    this.entries.delete(key);
    this.entries.set(key, entry);
    return entry.block;
  }

  /**
   * Caches the block under the key as the most recently used, replacing any block
   * there, and evicts least recently used blocks past the budget. A raw block takes the
   * floor of each clock it holds. The block it sets is never evicted. Call it again
   * after the block changes, so its new size counts against the budget.
   */
  set(key: string, block: cacheBlock.Block): void {
    if (block instanceof cacheBlock.Raw) {
      for (const clock of block.clocks)
        this.clockState(clock).channels.add(block.channel);
      const state = this.channelState(block.channel);
      const newest = block.newestClock;
      if (newest != null && state.live == null) this.setClock(block.channel, newest);
      this.applyFloor(block);
      this.changed(block.channel);
      if (block.counted) state.newest = Math.max(block.tile, state.newest);
    }
    const bytes = block.bytes + ENTRY_OVERHEAD;
    const prev = this.entries.get(key);
    this.bytes += bytes - (prev?.bytes ?? 0);
    this.retain(block);
    if (prev != null) this.release(prev.block);
    this.entries.delete(key);
    this.entries.set(key, { block, bytes });
    this.evict(key);
  }

  /**
   * Moves a subscription's pins from the blocks it served to the blocks it serves now,
   * then evicts least recently used blocks past the budget.
   */
  repin(prev: Set<cacheBlock.Block>, next: Set<cacheBlock.Block>): void {
    prev.forEach((b) => {
      if (!next.has(b)) b.pins--;
    });
    next.forEach((b) => {
      if (!prev.has(b)) b.pins++;
    });
    this.evict(null);
  }

  /**
   * Holds the block until the fetch settles, then evicts least recently used blocks
   * past the budget.
   * @returns the fetch, which the block keeps as pending until it settles.
   */
  hold(block: cacheBlock.Raw, fetch: Promise<void>): Promise<void> {
    const pending = fetch.finally(() => {
      if (block.pending !== pending) return;
      block.pending = null;
      this.evict(null);
    });
    block.pending = pending;
    return pending;
  }

  // Evicts least recently used blocks that are not held, other than the kept one, until
  // the store fits its budget. A held raw block also holds the stamps of its clocks.
  private evict(kept: string | null): void {
    // A Map iterator walks past the holes that deletes leave, so the check comes first.
    if (this.bytes <= this.budget) return;
    let stamps: Set<string> | null = null;
    const draws = (k: string, block: cacheBlock.Block): boolean => {
      if (!(block instanceof cacheBlock.Raw)) return false;
      stamps ??= this.heldStamps(kept);
      return stamps.has(k);
    };
    let visits = this.entries.size;
    for (const [k, entry] of this.entries) {
      if (this.bytes <= this.budget || visits-- === 0) break;
      if (k === kept) continue;
      if (!entry.block.held && !draws(k, entry.block)) {
        this.delete(k);
        if (entry.block instanceof cacheBlock.Raw) this.dropUntimed(entry.block);
      } else {
        // A held block is in use, so it moves to the back as the most recently used.
        this.entries.delete(k);
        this.entries.set(k, entry);
      }
    }
  }

  // Drops the blocks that are not held, at the tile of the evicted stamp block, whose
  // fetched series are on its clock. Their coverage would keep a read from fetching
  // their stamps again. A held block keeps the stamp block cached.
  private dropUntimed(stamps: cacheBlock.Raw): void {
    const clock = stamps.channel;
    this.clocks.get(clock)?.channels.forEach((ch) => {
      if (ch === clock) return;
      const block = this.peekRaw(ch, stamps.tile);
      if (block != null && !block.held && block.fetchedOf(clock).length > 0)
        this.delete(cacheBlock.rawKey(ch, stamps.tile));
    });
  }

  // Returns the keys of the stamp blocks that held raw blocks and the kept block draw
  // on. It reads each block's clocks now, since a block learns a clock before the store
  // sets it.
  private heldStamps(kept: string | null): Set<string> {
    const stamps = new Set<string>();
    for (const [k, { block }] of this.entries)
      if (block instanceof cacheBlock.Raw && (block.held || k === kept))
        for (const clock of block.clocks)
          if (clock !== 0 && clock !== block.channel)
            stamps.add(cacheBlock.rawKey(clock, block.tile));
    return stamps;
  }

  /** Removes the block cached under the key. */
  delete(key: string): void {
    const entry = this.entries.get(key);
    if (entry == null) return;
    if (entry.block instanceof cacheBlock.Raw) this.changed(entry.block.channel);
    this.entries.delete(key);
    this.bytes -= entry.bytes;
    this.release(entry.block);
  }

  // Counts the block as a holder of each of its shared buffers, and a buffer's bytes
  // when the block is its first holder.
  private retain(block: cacheBlock.Block): void {
    block.shared?.forEach(({ buffer }) => {
      const holders = this.holders.get(buffer) ?? 0;
      if (holders === 0) this.bytes += buffer.byteLength;
      this.holders.set(buffer, holders + 1);
    });
  }

  // Removes the block as a holder of each of its shared buffers, and a buffer's bytes
  // when the block was its last holder.
  private release(block: cacheBlock.Block): void {
    block.shared?.forEach(({ buffer }) => {
      const holders = this.holders.get(buffer) ?? 0;
      if (holders > 1) this.holders.set(buffer, holders - 1);
      else {
        this.holders.delete(buffer);
        this.bytes -= buffer.byteLength;
      }
    });
  }

  /**
   * @returns true when the block's fetched samples are too old to answer reads. A held
   * block never expires, nor does a sealed block that history signals keep valid.
   */
  expired(block: cacheBlock.Block): boolean {
    if (block.held) return false;
    const age = this.now().valueOf() - block.fetchedAt.valueOf();
    if ((age < 0n ? -age : age) < this.staleThreshold.valueOf()) return false;
    return !this.signaled(block);
  }

  // A sealed block fetched while the stream carried the history signals stays valid
  // until a signal names it. The signals name only the channels stored on the node, and
  // never an append.
  private signaled(block: cacheBlock.Block): boolean {
    const node = this.node();
    return (
      block.sealed &&
      this.signalsSince != null &&
      node != null &&
      this.channels.get(block.channel)?.leaseholder === node &&
      !block.fetchedAt.before(this.signalsSince)
    );
  }

  /** @returns the handle of a channel that setChannel recorded. */
  handleOf(ch: channel.Key): string | undefined {
    return this.channels.get(ch)?.handle;
  }

  /**
   * @returns true when the channel is a calculation with a clock of its own. Each of
   * its stamps has one sample, and history can give the sample another number than the
   * stream did. On the clock of an input, several samples can share a stamp.
   */
  hasOwnClock(ch: channel.Key): boolean {
    const { calculated, clock } = this.channels.get(ch) ?? {};
    return calculated === true && clock != null && channel.isCalculationClock(clock);
  }

  /** @returns true when the Core stores the channel's samples. */
  stored(ch: channel.Key): boolean {
    return this.channels.get(ch)?.leaseholder != null;
  }

  /**
   * Restarts the time from which history signals count as delivered, after the stream
   * dropped frames that could hold them. A sealed block fetched before now then stays
   * valid only until it is older than the stale threshold, and a held block until it
   * is released.
   */
  restartSignals(): void {
    if (this.signalsSince != null) this.signalsSince = this.now();
  }

  /**
   * Records the channel, which decides whether history signals name it. The store
   * learns the channel's clock from its series, not from the record.
   */
  setChannel(p: channel.Payload): void {
    const state = this.channelState(p.key);
    state.handle = p.handle;
    state.leaseholder = p.virtual ? undefined : p.leaseholder;
    if (!p.virtual || p.calculated) state.streamed = null;
    if (!p.calculated) return;
    state.calculated = true;
    if (state.clock != null) this.clockState(state.clock).calculation = true;
  }

  /**
   * Records the clock of the channel's newest series: one a block holds, or one a read
   * or the stream brought. Call it only with the clock of a series of the channel.
   */
  setClock(ch: channel.Key, clock: number): void {
    if (clock === 0) return;
    const state = this.channelState(ch);
    state.clock = clock;
    if (state.calculated) this.clockState(clock).calculation = true;
  }

  /**
   * Records whether the channel has history to read. A calculated channel with history
   * gives the samples of each raw block that the stream leaves to its history, so a
   * read fetches the block again. One with none keeps them.
   */
  setHistoryless(ch: channel.Key, historyless: boolean): void {
    this.channelState(ch).historyless = historyless;
  }

  /** @returns true when the channel has no history to read. */
  isHistoryless(ch: channel.Key): boolean {
    return this.channels.get(ch)?.historyless === true;
  }

  /** Sets the channel that carries the history signals. */
  setSignalKey(key: channel.Key): void {
    this.signalKey = key;
  }

  /** Records the keys the stream has acked. */
  setAcked(keys: Set<channel.Key>): void {
    const flowing = this.signalKey != null && keys.has(this.signalKey);
    if (!flowing) this.signalsSince = null;
    else this.signalsSince ??= this.now();
  }

  /** Registers a handler for changed spans of history. */
  onInvalidate(handler: InvalidateHandler): destructor.Destructor {
    this.invalidateHandlers.add(handler);
    return () => this.invalidateHandlers.delete(handler);
  }

  /**
   * Drops the cached samples of the channel over the time range, or of every channel
   * when the channel is null. Set missed when the stream missed frames, not when
   * history changed. A missed span keeps the samples of a raw block before its start.
   */
  invalidate(
    ch: channel.Key | null = null,
    tr: TimeRange = TimeRange.MAX,
    missed = false,
  ): void {
    const touched = [...this.entries]
      .map(([key, { block }]) => [key, block] as const)
      .filter(([, b]) => (ch == null || b.channel === ch) && b.range.overlapsWith(tr));
    for (const [key, block] of touched)
      if (!(block instanceof cacheBlock.Raw)) this.delete(key);
      else if (missed && this.truncate(block, tr.start)) this.set(key, block);
      else if (block.expire()) this.set(key, block);
    this.invalidateHandlers.forEach((h) => h(ch, tr, missed));
  }

  /**
   * Records that a tile of the channel is read up to the time. A tile that ends after
   * now does not count, since samples on time still land in it.
   */
  setTiled(ch: channel.Key, end: TimeStamp): void {
    if (end.after(this.now())) return;
    const state = this.channelState(ch);
    state.tiledTo = TimeStamp.max(state.tiledTo, end);
  }

  /**
   * @returns the time up to which tiles of the channel were read. A streamed sample
   * before it is late: a tile can miss it.
   */
  tiledTo(ch: channel.Key): TimeStamp {
    return this.channels.get(ch)?.tiledTo ?? TimeStamp.MIN;
  }

  /**
   * Drops the cached tiles of the channel that miss late samples in the time range. A
   * sealed tile misses none, and raw blocks take the samples from the stream.
   */
  outdate(ch: channel.Key, tr: TimeRange): void {
    const outdated = [...this.entries].filter(
      ([, { block: b }]) =>
        b.channel === ch &&
        !b.sealed &&
        !(b instanceof cacheBlock.Raw) &&
        b.range.overlapsWith(tr),
    );
    for (const [key] of outdated) this.delete(key);
  }

  // Cuts the raw block at the time, using the stamp block of each of its clocks to
  // find the samples before it. Returns false when the block cannot be cut there, or
  // when the cut would drop the sample that the start of a clock's floor marks.
  private truncate(block: cacheBlock.Raw, at: TimeStamp): boolean {
    if (block.joined || !at.after(block.coveredStart)) return false;
    if (!at.before(block.coveredEnd)) return true;
    for (const clock of block.clocks) {
      const start = this.clocks.get(clock)?.floor?.start;
      if (
        start != null &&
        this.rawTile(start.time) === block.tile &&
        at.before(start.time)
      )
        return false;
    }
    return this.cut(block, at);
  }

  private cut(block: cacheBlock.Raw, at: TimeStamp): boolean {
    return block.truncate(at, (s) => {
      if (s.clock === block.channel) return s;
      if (s.clock === 0) return undefined;
      return this.peekRaw(s.clock, block.tile)?.stampsOf(s);
    });
  }

  /**
   * Moves the coverage of a calculated channel back to the commit point, since the
   * outputs after it can still change. Call it once the channel has no stream, which
   * reads up to its newest sample.
   */
  settle(ch: channel.Key): void {
    const state = this.channels.get(ch);
    if (state?.calculated !== true || state.historyless) return;
    const commitPoint = this.commitPoint(ch);
    for (let i = this.rawTile(commitPoint); i <= this.newestBlock(ch); i++) {
      const block = this.peekRaw(ch, i);
      if (block == null || block.joined || !block.coveredEnd.after(commitPoint))
        continue;
      if (!this.cut(block, TimeStamp.max(commitPoint, block.range.start)))
        block.expire();
      this.set(cacheBlock.rawKey(ch, i), block);
    }
  }

  /**
   * Records stamps of the clock that came with the samples of another channel, in the
   * raw blocks of the clock's channel. They tell the times of those samples.
   */
  addStamps(clock: number, stamps: Series): void {
    if (clock === 0 || stamps.length === 0) return;
    this.clockState(clock).channels.add(clock);
    cacheBlock.split([stamps], [stamps], this.rawLevel).forEach(({ series }, tile) => {
      // The block keeps its fetched samples past the stale threshold, since other
      // channels' cached samples take their stamps from them.
      const block =
        this.findRaw(clock, tile) ??
        new cacheBlock.Raw(clock, tile, this.now, this.rawLevel);
      series.forEach((p) => block.addStamps(p));
      this.set(cacheBlock.rawKey(clock, tile), block);
    });
  }

  /**
   * @returns the clock of the channel: the clock of its stream's buffer, else the one
   * of its newest series. Undefined when no series of the channel is known.
   */
  clock(ch: channel.Key): number | undefined {
    const state = this.channels.get(ch);
    const streamed = state?.live?.buffer.leadingBuffer?.clock;
    return streamed != null && streamed !== 0 ? streamed : state?.clock;
  }

  /**
   * @returns the channel's raw block at the tile, cached empty when absent. An expired
   * block comes back without its fetched samples.
   * @throws {UnexpectedError} if another kind of block holds the raw block's key.
   */
  raw(ch: channel.Key, tile: number): cacheBlock.Raw {
    const cached = this.findRaw(ch, tile);
    const key = cacheBlock.rawKey(ch, tile);
    if (cached == null) {
      const block = new cacheBlock.Raw(ch, tile, this.now, this.rawLevel);
      this.set(key, block);
      return block;
    }
    if (this.expired(cached) && cached.expire()) this.set(key, cached);
    return cached;
  }

  /**
   * @returns the channel's raw block at the tile, or undefined when none is cached.
   * @throws {UnexpectedError} if another kind of block holds the raw block's key.
   */
  findRaw(ch: channel.Key, tile: number): cacheBlock.Raw | undefined {
    const key = cacheBlock.rawKey(ch, tile);
    const cached = this.get(key);
    if (cached == null) return undefined;
    if (!(cached instanceof cacheBlock.Raw))
      throw new UnexpectedError(`block ${key} is not a raw block`);
    return cached;
  }

  /**
   * @returns true when the channel's raw blocks hold every sample of the series, by its
   * alignment. A series with no time range is never held, since no block is known.
   */
  holds(ch: channel.Key, s: Series): boolean {
    if (s.timeRange.isZero || s.length === 0) return false;
    const first = this.rawTile(s.timeRange.start);
    const last = this.rawTile(s.timeRange.end.sub(TimeSpan.NANOSECOND));
    let upper = s.alignment;
    for (let tile = first; tile <= last; tile++) {
      const block = this.findRaw(ch, tile);
      if (block == null) return false;
      upper = block.heldTo(s, upper);
    }
    return upper >= s.alignmentBounds.upper;
  }

  /**
   * @returns the tile of the newest raw block of the channel that a read or the stream
   * filled with samples, or -Infinity when none did.
   */
  newestBlock(ch: channel.Key): number {
    return this.channels.get(ch)?.newest ?? -Infinity;
  }

  /**
   * @returns a count that moves each time a raw block of the channel gains or loses a
   * series. A stream that grows the open block's buffer in place leaves it alone.
   */
  epoch(ch: channel.Key): number {
    return this.channels.get(ch)?.epoch ?? 0;
  }

  /**
   * Records a series the stream carried for the channel, unless the channel is stored
   * or calculated. A series older than the one held is dropped, so the newest stays.
   */
  recordStreamed(ch: channel.Key, s: Series): void {
    const state = this.channelState(ch);
    if (state.leaseholder != null || state.calculated) return;
    const held = state.streamed;
    if (held == null || !s.timeRange.end.before(held.timeRange.end)) state.streamed = s;
  }

  /** @returns the newest series the stream carried for the channel, if any. */
  newestStreamed(ch: channel.Key): Series | null {
    return this.channels.get(ch)?.streamed ?? null;
  }

  /** @returns where the raw samples of the clock start, if it was trimmed. */
  floor(clock: number): Floor | undefined {
    const floor = this.clocks.get(clock)?.floor;
    if (floor == null) return undefined;
    return { start: floor.start.time, kept: floor.kept?.time };
  }

  /** @returns the block the stream is writing the channel's samples into, if any. */
  open(ch: channel.Key): cacheBlock.Raw | null {
    return this.channels.get(ch)?.live?.block ?? null;
  }

  /**
   * Opens the block for the stream's samples of its channel. The block it replaces
   * closes. It is complete when the stream moved past it. Otherwise its coverage stays
   * where its streamed samples end. The store keeps an open block.
   */
  join(block: cacheBlock.Raw): void {
    const live = this.liveOf(block.channel);
    if (live.block === block) return;
    if (live.block != null) this.seal(live, live.block.tile < block.tile);
    block.buffer = live.buffer;
    live.block = block;
    this.set(cacheBlock.rawKey(block.channel, block.tile), block);
  }

  /**
   * Appends a piece in one raw block to the stream's buffer of the block's channel, and
   * extends the block's coverage to the end of the piece. The block opens as by
   * {@link join}. Each piece keeps its own time range.
   * @param block - The block that holds the piece.
   * @param p - The piece.
   * @param newRun - True when the piece holds the first sample a writer wrote.
   */
  append(block: cacheBlock.Raw, p: Series, newRun = false): void {
    const live = this.liveOf(block.channel);
    this.setClock(block.channel, p.clock);
    const opened = live.block !== block;
    if (opened) this.join(block);
    if (newRun) {
      flushInto(block, live.buffer);
      live.buffer.startRun();
    }
    const res = live.buffer.write(new MultiSeries([p]));
    const flushed = res.flushed.series.length > 0;
    if (flushed) block.fill(res.flushed.series, block.coveredEnd);
    block.extend(p.timeRange.end, p);
    if (opened || flushed || res.allocated.series.length > 0)
      this.set(cacheBlock.rawKey(block.channel, block.tile), block);
    if (p.clock === 0) return;
    // The channels of a clock hold the same samples, so the first append of a span
    // trims for all of them. Writers of one clock stream in their own numbers.
    const end = p.alignmentBounds.upper;
    const state = this.clockState(p.clock);
    const { trimmed } = state;
    if (
      trimmed != null &&
      cacheBlock.domainOf(trimmed) === cacheBlock.domainOf(end) &&
      end <= trimmed
    )
      return;
    state.trimmed = end;
    this.trim(p.clock, block);
  }

  /**
   * Closes the channel's open block, stamping the end of its buffer. Call it when the
   * stream stops delivering the channel, so reads fetch the span it will not deliver.
   */
  flush(ch: channel.Key): void {
    const live = this.channels.get(ch)?.live;
    if (live != null) this.seal(live);
  }

  /** Drops every block and stream buffer. */
  close(): void {
    this.channels.forEach(({ live }) => live?.buffer.close());
    this.channels.clear();
    this.clocks.clear();
    this.invalidateHandlers.clear();
    this.entries.clear();
    this.holders.clear();
    this.bytes = 0;
  }

  // Closes the open block. It keeps its streamed samples as fetched ones, and is
  // complete when the stream moved past it.
  private seal(live: Live, complete = false): void {
    const { block } = live;
    if (block == null) return;
    flushInto(block, live.buffer);
    if (complete) block.extend(block.range.end);
    block.buffer = null;
    live.block = null;
    this.set(cacheBlock.rawKey(block.channel, block.tile), block);
    this.setProvisional(block);
  }

  /**
   * Records that the raw block holds samples of a calculation that history can still
   * change, so {@link yieldToHistory} drops them. A block of a stored channel, or of a
   * calculation with no history, stays as it is.
   */
  setProvisional(block: cacheBlock.Raw): void {
    if (this.isHistoryless(block.channel)) return;
    for (const clock of block.clocks) {
      const state = this.clocks.get(clock);
      if (state?.calculation === true) state.provisionalTiles.add(block.tile);
    }
  }

  /**
   * Drops the provisional samples of the raw blocks of each calculation on the clock of
   * ch, and of the clock, at the tile once the stream has left each of them and the
   * commit point has passed the tile, so a read fetches them again from history. The
   * stream of a calculation brings only the stamps of its own samples, so the block of
   * the clock can miss others. A calculation with no history keeps its samples and
   * their stamps, and so does a block that history already replaced. The blocks of
   * stored channels stay.
   * @param ch - A channel on the clock, or the clock.
   * @param tile - The raw tile of the blocks.
   */
  yieldToHistory(ch: channel.Key, tile: number): void {
    const clock = this.channels.get(ch)?.clock;
    if (clock == null) return;
    const state = this.clocks.get(clock);
    if (state?.provisionalTiles.has(tile) !== true) return;
    // The reader trusts a calculation's history only up to its own commit point, and ch
    // can be an input on the same clock, whose commit point is later.
    const committed = this.now().sub(CALCULATION_COMMIT_MARGIN);
    const { end } = grid.tileRange({ level: this.rawLevel, tile });
    if (end.after(committed)) return;
    const own = channel.isCalculationClock(clock);
    const blocks: cacheBlock.Raw[] = [];
    for (const key of state.channels) {
      if (key !== clock && this.channels.get(key)?.calculated !== true) continue;
      const b = this.peekRaw(key, tile);
      if (b == null) continue;
      if (b.joined) return;
      if (!this.isHistoryless(key)) blocks.push(b);
      // Only the stream brings the stamps of its samples on the clock of a calculation,
      // so each block on that clock stays, one of a calculation with history too.
      else if (own) return;
    }
    state.provisionalTiles.delete(tile);
    // History can number a time of an own clock anew, so no stamp of the stream stays.
    for (const b of blocks) {
      if (own && b.channel === clock) b.trimStamps(b.range.end);
      if (b.expire()) this.set(cacheBlock.rawKey(b.channel, b.tile), b);
    }
  }

  // Moves the clock's floor once more than half the sample limit streamed past it. The
  // new floor keeps a quarter of the limit, and never passes the commit point. Each
  // block of the clock's channels at either floor takes it again. open is the block the
  // stream writes the samples of a channel on the clock into.
  private trim(clock: number, open: cacheBlock.Raw): void {
    const state = this.clockState(clock);
    const prev = state.floor;
    const keep = this.liveSamples / 4;
    const committed = this.commitPoint(open.channel);
    let since = 0;
    let next: Mark | null = null;
    walk: for (let i = open.tile; ; i--) {
      const block = i === open.tile ? open : this.peekRaw(open.channel, i);
      if (block == null) break;
      const series = block.seriesIn(TimeRange.MAX).filter((s) => s.clock === clock);
      for (let j = series.length - 1; j >= 0; j--) {
        const s = series[j];
        if (prev != null && s.timeRange.start.before(prev.start.time)) break walk;
        since += s.length;
        if (next == null && since >= keep && !s.timeRange.start.after(committed))
          next = { time: s.timeRange.start, alignment: s.alignment };
        if (next != null && since > 2 * keep) break walk;
      }
    }
    if (
      next == null ||
      since <= 2 * keep ||
      (prev != null && !next.time.after(prev.start.time))
    )
      return;
    const kept = prev?.start;
    state.floor = { start: next, kept };
    const tiles = new Set(
      [next, kept].flatMap((m) => (m == null ? [] : [this.rawTile(m.time)])),
    );
    for (const ch of state.channels) {
      for (const tile of tiles) {
        const block = this.peekRaw(ch, tile);
        if (block != null) this.set(cacheBlock.rawKey(ch, tile), block);
      }
      this.changed(ch);
    }
  }

  // Drops the samples of each clock of the block before the clock's kept floor, and
  // splits them at both floors, so that every channel on the clock draws from them. The
  // block of a clock's channel also drops the stamps of the clock before it.
  private applyFloor(block: cacheBlock.Raw): void {
    for (const clock of block.clocks) {
      const floor = this.clocks.get(clock)?.floor;
      if (floor == null) continue;
      const { start, kept } = floor;
      if (this.rawTile(start.time) === block.tile)
        block.split(clock, start.alignment, start.time);
      if (kept != null && this.rawTile(kept.time) === block.tile) {
        block.split(clock, kept.alignment, kept.time);
        block.trim(clock, kept.time);
      }
    }
    const kept = this.clocks.get(block.channel)?.floor?.kept;
    if (kept != null && this.rawTile(kept.time) === block.tile)
      block.trimStamps(kept.time);
  }

  // Returns the cached raw block, leaving its recency alone.
  private peekRaw(ch: channel.Key, tile: number): cacheBlock.Raw | undefined {
    const block = this.entries.get(cacheBlock.rawKey(ch, tile))?.block;
    return block instanceof cacheBlock.Raw ? block : undefined;
  }

  private rawTile(ts: TimeStamp): number {
    return cacheBlock.rawTile(ts, this.rawLevel);
  }

  private changed(ch: channel.Key): void {
    this.channelState(ch).epoch++;
  }

  private channelState(ch: channel.Key): ChannelState {
    return map.getOrInsert(this.channels, ch, () => ({
      calculated: false,
      historyless: false,
      newest: -Infinity,
      epoch: 0,
      tiledTo: TimeStamp.MIN,
      streamed: null,
      live: null,
    }));
  }

  private clockState(clock: number): ClockState {
    return map.getOrInsert(this.clocks, clock, () => ({
      channels: new Set(),
      calculation: false,
      provisionalTiles: new Set(),
    }));
  }

  private liveOf(ch: channel.Key): Live {
    return (this.channelState(ch).live ??= {
      buffer: new dynamic.Dynamic({
        dynamicBufferSize: this.dynamicBufferSize,
        maxBufferSize: this.liveSamples / 16,
        instrumentation: this.instrumentation?.child(`live-${ch}`),
        now: this.now,
      }),
      block: null,
    });
  }
}
