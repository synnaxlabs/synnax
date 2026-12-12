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
import { reader } from "@/framer/cache/reader";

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
   * About the most raw samples the store keeps of each streamed channel with a known
   * index. A channel keeps more while its samples since the commit point outnumber a
   * quarter of the limit.
   * @default 2 ** 17
   */
  liveSamples?: number;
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

// A sample of an index channel.
interface Mark {
  time: TimeStamp;
  alignment: bigint;
  // pending is true while history refills the block of the mark, whose stamps then find
  // the alignment of the mark by its time.
  pending?: boolean;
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
 * @returns true when a calculation writes the channel's samples. It writes a calculated
 * channel and the virtual index of one.
 */
export const calculated = (p: channel.Payload): boolean =>
  channel.isCalculated(p) || (p.virtual && p.isIndex);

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
  private readonly budget: number;
  private readonly staleThreshold: TimeSpan;
  private readonly dynamicBufferSize: number | TimeSpan;
  private readonly instrumentation?: alamos.Instrumentation;
  private readonly now: () => TimeStamp;
  private readonly node: () => number | undefined;
  // Map order is recency order: a get moves its entry to the end.
  private readonly entries = new Map<string, Entry>();
  private readonly live = new Map<channel.Key, Live>();
  // newest holds the newest raw block that held samples of each channel. A block that
  // leaves stays its newest.
  private readonly newest = new Map<channel.Key, number>();
  // epochs counts the changes to the series of each channel's raw blocks.
  private readonly epochs = new Map<channel.Key, number>();
  // streamed holds the newest streamed series of each channel with no stored samples.
  private readonly streamed = new Map<channel.Key, Series>();
  private bytes = 0;
  // The count of blocks that hold each shared buffer.
  private readonly holders = new Map<ArrayBuffer, number>();
  private readonly names = new Map<channel.Key, string>();
  // leaseholders holds the node of each stored channel.
  private readonly leaseholders = new Map<channel.Key, number>();
  private readonly liveSamples: number;
  // clockOf holds the clock of each known channel, an index itself included, for the
  // streamer.
  private readonly clockOf = new Map<channel.Key, number>();
  // floors holds the raw sample floor of each trimmed clock, and the floor before it.
  private readonly floors = new Map<number, { start: Mark; kept?: Mark }>();
  // channelsOf holds the channels whose raw blocks hold a series or a stamp count of
  // each clock.
  private readonly channelsOf = new Map<number, Set<channel.Key>>();
  // calculations holds the clocks of calculated channels: the index each calculation
  // writes with its samples.
  private readonly calculations = new Set<number>();
  // historyless holds the channels that have no history to read.
  private readonly historyless = new Set<channel.Key>();
  // streamedTiles holds the raw tiles of each calculation clock whose blocks hold
  // samples that the stream left and that history has not replaced.
  private readonly streamedTiles = new Map<number, Set<number>>();
  private signalKey: channel.Key | null = null;
  // signalsSince is when the stream last acked the history signals, or null when it
  // does not carry them.
  private signalsSince: TimeStamp | null = null;
  private readonly invalidateHandlers = new Set<InvalidateHandler>();

  constructor({
    budget = DEFAULT_BUDGET,
    staleThreshold = DEFAULT_STALE_THRESHOLD,
    dynamicBufferSize = grid.tileSpan(cacheBlock.RAW_LEVEL),
    liveSamples = DEFAULT_LIVE_SAMPLES,
    instrumentation,
    now = () => TimeStamp.now(),
    node = () => undefined,
  }: Props = {}) {
    this.budget = budget.valueOf();
    this.staleThreshold = staleThreshold;
    this.dynamicBufferSize = dynamicBufferSize;
    this.liveSamples = liveSamples;
    this.instrumentation = instrumentation;
    this.now = now;
    this.node = node;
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
        map.getOrInsert(this.channelsOf, clock, () => new Set()).add(block.channel);
      this.resolveFloor(block);
      this.applyFloor(block);
      this.changed(block.channel);
      if (block.counted)
        this.newest.set(
          block.channel,
          Math.max(block.tile, this.newest.get(block.channel) ?? -Infinity),
        );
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
  // the store fits its budget.
  private evict(kept: string | null): void {
    // A Map iterator walks past the holes that deletes leave, so the check comes first.
    if (this.bytes <= this.budget) return;
    let visits = this.entries.size;
    for (const [k, entry] of this.entries) {
      if (this.bytes <= this.budget || visits-- === 0) break;
      if (k === kept) continue;
      if (!entry.block.held) this.delete(k);
      else {
        // A held block is in use, so it moves to the back as the most recently used.
        this.entries.delete(k);
        this.entries.set(k, entry);
      }
    }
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
      this.leaseholders.get(block.channel) === node &&
      !block.fetchedAt.before(this.signalsSince)
    );
  }

  /** @returns the name of a channel that setChannel recorded. */
  nameOf(ch: channel.Key): string | undefined {
    return this.names.get(ch);
  }

  /** @returns true when the Core stores the channel's samples. */
  stored(ch: channel.Key): boolean {
    return this.leaseholders.has(ch);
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
   * Records the channel, which decides whether history signals name it, and which clock
   * the streamer groups its missed spans under.
   */
  setChannel(p: channel.Payload): void {
    this.names.set(p.key, p.name);
    const index = p.isIndex ? p.key : p.index;
    if (index !== 0) {
      this.clockOf.set(p.key, index);
      this.clockOf.set(index, index);
    }
    if (p.virtual) this.leaseholders.delete(p.key);
    else this.leaseholders.set(p.key, p.leaseholder);
    if (p.calculated && index !== 0) this.calculations.add(index);
  }

  /**
   * Records whether the channel has history to read. A calculated channel with history
   * gives the samples of each raw block that the stream leaves to its history, so a
   * read fetches the block again. One with none keeps them.
   */
  setHistoryless(ch: channel.Key, historyless: boolean): void {
    if (historyless) this.historyless.add(ch);
    else this.historyless.delete(ch);
  }

  /** @returns true when the channel has no history to read. */
  isHistoryless(ch: channel.Key): boolean {
    return this.historyless.has(ch);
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

  // Cuts the raw block at the time, using the stamp block of each of its clocks to
  // count the stamps before it. Returns false when the block cannot be cut there, or
  // when the cut would drop the sample that the start of a clock's floor marks.
  private truncate(block: cacheBlock.Raw, at: TimeStamp): boolean {
    if (block.joined || !at.after(block.coveredStart)) return false;
    if (!at.before(block.coveredEnd)) return true;
    const offsets = new Map<number, number>();
    for (const clock of block.clocks) {
      const start = this.floors.get(clock)?.start;
      if (
        start != null &&
        cacheBlock.domainOf(start.alignment) === BigInt(block.tile) &&
        at.before(start.time)
      )
        return false;
      const stamps = clock === block.channel ? block : this.peekRaw(clock, block.tile);
      const offset = stamps?.indexOffset(at);
      if (offset == null) return false;
      offsets.set(clock, offset);
    }
    if (offsets.size === 0) return false;
    block.truncate(at, offsets);
    return true;
  }

  /**
   * @returns the clock of the channel: the clock of its stream's buffer, else the one
   * that setChannel recorded. Undefined when neither is known.
   */
  clock(ch: channel.Key): number | undefined {
    const streamed = this.live.get(ch)?.buffer.leadingBuffer?.clock;
    return streamed != null && streamed !== 0 ? streamed : this.clockOf.get(ch);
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
      const block = new cacheBlock.Raw(ch, tile, this.now);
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
   * @returns the tile of the newest raw block of the channel that a read or the stream
   * filled with samples, or -Infinity when none did.
   */
  newestBlock(ch: channel.Key): number {
    return this.newest.get(ch) ?? -Infinity;
  }

  /**
   * @returns a count that moves each time a raw block of the channel gains or loses a
   * series. A stream that grows the open block's buffer in place leaves it alone.
   */
  epoch(ch: channel.Key): number {
    return this.epochs.get(ch) ?? 0;
  }

  /**
   * Records a series the stream carried for the channel. A series older than the one
   * held is dropped, so a request whose lookup settles late cannot put back an older
   * sample.
   */
  recordStreamed(ch: channel.Key, s: Series): void {
    const held = this.streamed.get(ch);
    if (held != null && s.timeRange.end.before(held.timeRange.end)) return;
    this.streamed.set(ch, s);
  }

  /** @returns the newest series the stream carried for the channel, if any. */
  newestStreamed(ch: channel.Key): Series | null {
    return this.streamed.get(ch) ?? null;
  }

  /** @returns where the raw samples of the clock start, if it was trimmed. */
  floor(clock: number): Floor | undefined {
    const floor = this.floors.get(clock);
    if (floor == null) return undefined;
    return { start: floor.start.time, kept: floor.kept?.time };
  }

  /** @returns the block the stream is writing the channel's samples into, if any. */
  open(ch: channel.Key): cacheBlock.Raw | null {
    return this.live.get(ch)?.block ?? null;
  }

  /**
   * Opens the block for the stream's block-aligned samples of its channel. The block it
   * replaces closes. It is complete when the stream moved past it and each clock's
   * stamp block covers its tile. Otherwise its coverage stays where its streamed
   * samples end. The store keeps an open block.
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
   * Appends a block-aligned piece to the stream's buffer of the block's channel, and
   * extends the block's coverage to the end of the piece. The block opens as by
   * {@link join}. The series of one run touch in time, as a read's series do, and the
   * series of two runs do not. A piece that the block marks with another stretch than
   * the buffer's starts a new series.
   * @param block - The block that holds the piece.
   * @param p - The piece.
   * @param newRun - True when the piece holds the first sample a writer wrote.
   */
  append(block: cacheBlock.Raw, p: Series, newRun = false): void {
    const live = this.liveOf(block.channel);
    const opened = live.block !== block;
    if (opened) this.join(block);
    if (newRun) {
      flushInto(block, live.buffer);
      live.buffer.startRun();
    } else {
      const leading = live.buffer.leadingBuffer;
      if (leading != null && block.stretchOf(leading) !== block.stretchOf(p))
        flushInto(block, live.buffer);
      if (live.buffer.leadingBuffer == null) {
        if (block.fetchedOf(p.clock).length === 0)
          this.findRaw(block.channel, block.tile - 1)?.cutNewest(p.clock);
        p = block.continued(p);
      }
    }
    const res = live.buffer.write(new MultiSeries([p]));
    const flushed = res.flushed.series.length > 0;
    if (flushed) block.fill(res.flushed.series, block.coveredEnd);
    block.extend(p.timeRange.end, p);
    if (opened || flushed || res.allocated.series.length > 0)
      this.set(cacheBlock.rawKey(block.channel, block.tile), block);
    // A channel that times itself holds the stamp block of its clock.
    if (p.clock === block.channel) this.trim(p.clock, block);
  }

  /**
   * Closes the channel's open block, stamping the end of its buffer. Call it when the
   * stream stops delivering the channel, so reads fetch the span it will not deliver.
   */
  flush(ch: channel.Key): void {
    const live = this.live.get(ch);
    if (live != null) this.seal(live);
  }

  /** Drops every block and stream buffer. */
  close(): void {
    this.live.forEach(({ buffer }) => buffer.close());
    this.live.clear();
    this.invalidateHandlers.clear();
    this.entries.clear();
    this.newest.clear();
    this.streamed.clear();
    this.clockOf.clear();
    this.floors.clear();
    this.channelsOf.clear();
    this.streamedTiles.clear();
    this.holders.clear();
    this.bytes = 0;
  }

  // Closes the open block. It keeps its streamed samples as fetched ones, and is
  // complete when the stream moved past it and each clock's stamp block covers it.
  private seal(live: Live, complete = false): void {
    const { block } = live;
    if (block == null) return;
    flushInto(block, live.buffer);
    const counts = complete ? this.stampCounts(block) : null;
    if (counts != null) {
      block.fill([], block.range.end, counts);
      block.extend(block.range.end);
    }
    block.buffer = null;
    live.block = null;
    this.set(cacheBlock.rawKey(block.channel, block.tile), block);
    const clock = this.clockOf.get(block.channel);
    if (
      clock != null &&
      this.calculations.has(clock) &&
      !this.historyless.has(block.channel)
    )
      map.getOrInsert(this.streamedTiles, clock, () => new Set()).add(block.tile);
  }

  /**
   * Drops the streamed samples of the raw blocks of a calculation at the tile once the
   * stream has left each of them and the commit point has passed the tile, so a read
   * fetches them again from history. The data and its stamps go together, and each
   * floor mark of the tile then finds its alignment in the stamps of the read. A
   * calculation with no history keeps them, and so does a block that history already
   * replaced.
   * @param ch - The calculated channel, or its index.
   * @param tile - The raw tile of the blocks.
   */
  yieldToHistory(ch: channel.Key, tile: number): void {
    const clock = this.clockOf.get(ch);
    const tiles = clock == null ? undefined : this.streamedTiles.get(clock);
    if (clock == null || tiles?.has(tile) !== true) return;
    // The reader trusts history only up to the commit point.
    const { end } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile });
    if (end.after(this.now().sub(reader.COMMIT_MARGIN))) return;
    const blocks: cacheBlock.Raw[] = [];
    for (const key of this.channelsOf.get(clock) ?? []) {
      const b = this.peekRaw(key, tile);
      if (b == null) continue;
      if (b.joined || this.historyless.has(key)) return;
      blocks.push(b);
    }
    tiles.delete(tile);
    const floor = this.floors.get(clock);
    if (floor != null) {
      const domain = BigInt(tile);
      const pend = (m: Mark): Mark =>
        cacheBlock.domainOf(m.alignment) === domain ? { ...m, pending: true } : m;
      this.floors.set(clock, {
        start: pend(floor.start),
        kept: floor.kept == null ? undefined : pend(floor.kept),
      });
    }
    for (const b of blocks)
      if (b.expire()) this.set(cacheBlock.rawKey(b.channel, b.tile), b);
  }

  // Finds the alignment of each pending floor mark in the tile of block by its time,
  // once block holds the stamps of the mark's clock again. Each block of the clock's
  // channels at the tile then takes the floor.
  private resolveFloor(block: cacheBlock.Raw): void {
    const floor = this.floors.get(block.channel);
    if (floor == null) return;
    const tile = BigInt(block.tile);
    const resolve = (m: Mark): Mark => {
      if (m.pending !== true || cacheBlock.domainOf(m.alignment) !== tile) return m;
      // Block offsets count from the block start, and indexOffset gives null until the
      // stamps reach the mark.
      const offset = m.time.equals(block.range.start) ? 0 : block.indexOffset(m.time);
      if (offset == null) return m;
      return { time: m.time, alignment: cacheBlock.alignmentOf(block.tile, offset) };
    };
    const start = resolve(floor.start);
    const kept = floor.kept == null ? undefined : resolve(floor.kept);
    if (start === floor.start && kept === floor.kept) return;
    this.floors.set(block.channel, { start, kept });
    for (const ch of this.channelsOf.get(block.channel) ?? []) {
      if (ch === block.channel) continue;
      const b = this.peekRaw(ch, block.tile);
      if (b != null) this.set(cacheBlock.rawKey(ch, block.tile), b);
    }
  }

  // Moves the clock's floor once more than half the sample limit streamed past it. The
  // new floor keeps a quarter of the limit, and never passes the commit point. Each
  // block of the clock's channels at either floor takes it again. open is the clock's
  // stamp block: the block of the channel whose key is the clock.
  private trim(clock: number, open: cacheBlock.Raw): void {
    const prev = this.floors.get(clock);
    const keep = this.liveSamples / 4;
    const committed = this.now().sub(reader.COMMIT_MARGIN);
    let since = 0;
    let next: Mark | null = null;
    walk: for (let i = open.tile; ; i--) {
      const block = i === open.tile ? open : this.peekRaw(clock, i);
      if (block == null) break;
      const series = block.seriesIn(TimeRange.MAX);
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
    this.floors.set(clock, { start: next, kept });
    const domains = new Set(
      [next, kept].flatMap((m) =>
        m == null ? [] : [Number(cacheBlock.domainOf(m.alignment))],
      ),
    );
    for (const ch of this.channelsOf.get(clock) ?? []) {
      for (const domain of domains) {
        const block = this.peekRaw(ch, domain);
        if (block != null) this.set(cacheBlock.rawKey(ch, domain), block);
      }
      this.changed(ch);
    }
  }

  // Drops the samples of each clock of the block before the clock's kept floor, and
  // splits them at both floors, so that every channel on the clock draws from them.
  private applyFloor(block: cacheBlock.Raw): void {
    const tile = BigInt(block.tile);
    for (const clock of block.clocks) {
      const floor = this.floors.get(clock);
      if (floor == null) continue;
      const { start, kept } = floor;
      if (start.pending !== true && cacheBlock.domainOf(start.alignment) === tile)
        block.split(clock, start.alignment, start.time);
      if (
        kept != null &&
        kept.pending !== true &&
        cacheBlock.domainOf(kept.alignment) === tile
      ) {
        block.split(clock, kept.alignment, kept.time);
        block.trim(clock, kept.alignment, kept.time);
      }
    }
  }

  // Returns the stamps in the whole tile of each clock that times the block from
  // another channel's stamp block, or null when one does not cover the tile. A channel
  // that paused at the block's end holds fewer samples than its clock has stamps. Clock
  // 0 has no stamps.
  private stampCounts(block: cacheBlock.Raw): Map<number, number> | null {
    const counts = new Map<number, number>();
    for (const clock of block.clocks) {
      if (clock === 0 || clock === block.channel) continue;
      const stamps = this.peekRaw(clock, block.tile);
      if (stamps == null || stamps.coveredEnd.before(block.range.end)) return null;
      counts.set(clock, stamps.count(clock));
    }
    return counts;
  }

  // Returns the cached raw block, leaving its recency alone.
  private peekRaw(ch: channel.Key, tile: number): cacheBlock.Raw | undefined {
    const block = this.entries.get(cacheBlock.rawKey(ch, tile))?.block;
    return block instanceof cacheBlock.Raw ? block : undefined;
  }

  private changed(ch: channel.Key): void {
    this.epochs.set(ch, this.epoch(ch) + 1);
  }

  private liveOf(ch: channel.Key): Live {
    return map.getOrInsert(this.live, ch, () => ({
      buffer: new dynamic.Dynamic({
        dynamicBufferSize: this.dynamicBufferSize,
        maxBufferSize: this.liveSamples / 16,
        instrumentation: this.instrumentation?.child(`live-${ch}`),
        now: this.now,
      }),
      block: null,
    }));
  }
}
