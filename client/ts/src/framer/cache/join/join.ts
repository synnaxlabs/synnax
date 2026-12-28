// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { map, type Series, TimeRange, TimeStamp } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import type { store as cacheStore } from "@/framer/cache/store";

/**
 * Returns the stamps of a streamed series, with its alignment and length, or undefined
 * when the frame holds none.
 */
export type TimeOf = (s: Series) => Series | undefined;

// Returns true when the streamed series starts at the first sample a writer wrote.
const startsRun = (s: Series): boolean => cacheBlock.offsetOf(s.alignment) === 0;

/** A member of a join that waits for a catch-up read, and the wait it is in. */
export interface Wait {
  key: channel.Key;
  wait: number;
}

/** A wait whose catch-up read landed. */
export interface Landing extends Wait {
  /**
   * The first raw block the read fetched. The join writes no sample to an earlier
   * block that no read covers. Undefined when no earlier sample can be read.
   */
  from?: number;
}

// The streamed series a member holds while it waits. The oldest leave past a cap,
// since the catch-up read fetches their span anyway.
const RECENT = 1024;

// Appends the item, keeping at least the newest RECENT items. The oldest leave in bulk,
// so an append costs O(1) amortized.
const keep = <T>(list: T[], item: T): T[] => {
  list.push(item);
  return list.length < 2 * RECENT ? list : list.slice(-RECENT);
};

// A streamed series and its stamps.
interface Timed {
  series: Series;
  time?: Series;
}

class Member {
  joined = false;
  held: Timed[] = [];
  refs = 0;
  // fresh is true from a landing until the member places a streamed sample. A landing
  // that sends the member back to wait leaves it true, unless the member waits for a
  // read of the block of an unread sample.
  fresh = false;
  // readTo is the end of the newest sample the last catch-up read brought to a channel
  // with a clock of its own, or zero. A streamed sample before it is a repeat, whatever
  // its number.
  readTo = 0n;
  // from is the start of the first block the last catch-up read fetched.
  from = TimeStamp.MIN.valueOf();

  constructor(
    readonly key: channel.Key,
    readonly join: Join,
    // wait numbers the member's wait among the waits of every member, so a landing
    // knows the wait its read began in.
    public wait: number,
  ) {}

  take(): Timed[] {
    const { held } = this;
    this.held = [];
    return held;
  }

  hold(t: Timed): void {
    this.held = keep(this.held, t);
  }
}

class Join {
  readonly members = new Map<channel.Key, Member>();

  constructor(readonly clock: number) {}
}

/** A streamed series that a join holds, with its time and stretch. */
export interface Held {
  series: Series;
  /** The stamps of the series' samples, when the stream sent them. */
  time?: Series;
  /** The number of the series' Core alignment. */
  stretch: bigint;
}

/**
 * Joins the streams of joined channels to their raw blocks in the store. Channels join
 * by clock. A member holds its streamed series while it catches up with a read. Then
 * each streamed sample goes into the raw block of its stamp with its Core alignment,
 * and its stamp goes into the block of its clock. Dropped frames and changes to the
 * history of an open block reach the join as invalidations, which send a member back to
 * wait. Every method that can do so returns the clocks of the joins that wait.
 */
export class Joins {
  private readonly joins = new Map<number, Join>();
  private readonly members = new Map<channel.Key, Member>();
  // unclocked holds the count of joins of each channel that joins the clock of its
  // first streamed series.
  private readonly unclocked = new Map<channel.Key, number>();
  private readonly waits = new Set<number>();
  private lastWait = 0;

  constructor(private readonly store: cacheStore.Store) {}

  /**
   * Adds the channel to the join of its clock, which must be the clock of a series of
   * the channel. A channel with no known clock passes null, and joins the clock of its
   * first streamed series. A channel in a join stays in it, whatever the clock, so it
   * leaves by the clock that clockOf returns. A new member waits for a catch-up.
   */
  join(ch: channel.Key, clock: number | null): void {
    const m = this.members.get(ch);
    if (m != null) m.refs++;
    else if (clock != null) this.enlist(ch, clock).refs++;
    else map.increment(this.unclocked, ch);
  }

  /**
   * Removes the channel from the join of its clock, undoing one call to join. A channel
   * that joined with no clock passes null until a series names its clock.
   */
  leave(ch: channel.Key, clock: number | null): void {
    if (clock == null) {
      const refs = this.unclocked.get(ch) ?? 0;
      if (refs > 1) this.unclocked.set(ch, refs - 1);
      else this.unclocked.delete(ch);
      return;
    }
    const j = this.joins.get(clock);
    const m = j?.members.get(ch);
    if (j == null || m == null || --m.refs > 0) return;
    this.store.flush(ch);
    this.store.settle(ch);
    j.members.delete(ch);
    this.members.delete(ch);
    if (j.members.size === 0) this.joins.delete(clock);
  }

  /** Settles the samples of a catch-up read that landed after its channel left. */
  landedLate(ch: channel.Key): void {
    if (!this.members.has(ch)) this.store.settle(ch);
  }

  /** @returns true when the channel is in a join. */
  has(ch: channel.Key): boolean {
    return this.members.has(ch);
  }

  /** @returns the clock of the channel's join, or undefined when it is in none. */
  clockOf(ch: channel.Key): number | undefined {
    return this.members.get(ch)?.join.clock;
  }

  /** @returns the members of the clock's join that wait for a catch-up read. */
  waiting(clock: number): Wait[] {
    const j = this.joins.get(clock);
    if (j == null) return [];
    return [...j.members.values()]
      .filter((m) => !m.joined)
      .map((m) => ({ key: m.key, wait: m.wait }));
  }

  /**
   * @returns the streamed series that the channel's join holds for it while it waits
   * for a catch-up read, each with its time.
   * @param end - The series hold only the samples stamped before end.
   */
  held(ch: channel.Key, end: TimeStamp = TimeStamp.MAX): Held[] {
    const m = this.members.get(ch);
    if (m == null || m.joined) return [];
    return m.held.flatMap((t) => before(t, end.valueOf()));
  }

  /** @returns true when the channel's join has caught up with its stream. */
  joined(ch: channel.Key): boolean {
    return this.members.get(ch)?.joined === true;
  }

  /**
   * @returns true when the channel's last landing failed to join it: the landing sent
   * it back to wait, or it waited again before it placed a streamed sample. A member
   * that waits for a read of the block of an unread sample has not bounced.
   */
  bounced(ch: channel.Key): boolean {
    const m = this.members.get(ch);
    return m != null && !m.joined && m.fresh;
  }

  /**
   * @returns the first raw block a catch-up read of the channel must fetch: the block
   * that has its commit point at now, or an earlier one of a held sample that a window
   * or a read holds and no read covers. The landing skips the other earlier samples. A
   * first held series with no stamps counts by its time range. A stream drop never
   * moves the block back, since windows read the raw blocks they need before it.
   */
  catchUpFrom(ch: channel.Key, now: TimeStamp): number {
    const from = cacheBlock.rawTile(now.sub(this.store.commitMargin(ch)));
    const m = this.members.get(ch);
    if (m == null) return from;
    const { start } = grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile: from });
    let tile = from;
    for (const t of m.held)
      tile = Math.min(tile, this.awaitedTile(m, t, start.valueOf()) ?? from);
    const first = m.held.find(({ series }) => series.length > 0);
    if (first == null || !isUnstamped(first) || first.series.timeRange.isZero)
      return tile;
    return Math.min(tile, cacheBlock.rawTile(first.series.timeRange.start));
  }

  /**
   * Marks the members of the clock's join as caught up, and writes the series they held
   * in the order they arrived. A member that waited again since its wait began stays
   * waiting, since its read can miss samples the stream skipped. So does one that holds
   * a sample of a block before its read that no read covers, when the block is in use.
   * @param waits - The waits the catch-up reads began in.
   * @param historyless - True when the members have no history to read.
   * @returns the clocks of the joins that wait.
   */
  landed(clock: number, waits: Landing[], historyless = false): Set<number> {
    const j = this.joins.get(clock);
    if (j == null) return this.drain();
    waits.forEach(({ key, wait, from }) => {
      const m = j.members.get(key);
      if (m == null || m.wait !== wait) return;
      m.joined = true;
      this.store.setHistoryless(key, historyless);
      m.fresh = true;
      m.from = (
        from == null
          ? TimeStamp.MIN
          : grid.tileRange({ level: cacheBlock.RAW_LEVEL, tile: from }).start
      ).valueOf();
      const read = this.store.newestBlock(key);
      if (this.store.hasOwnClock(key) && Number.isFinite(read))
        m.readTo = this.store.raw(key, read).coveredEnd.valueOf();
      const held = m.take();
      // The read can miss a series the stream sent with no stamps while it was in
      // flight. The series after the first one it missed stay held, so the open
      // block's coverage stops before it and the next catch-up read fetches it.
      const missed = (t: Timed): boolean =>
        isUnstamped(t) && !this.store.holds(key, t.series);
      const gap = held.findIndex((t) => missed(t) || this.awaitedTile(m, t) != null);
      const placed = gap === -1 ? held : held.slice(0, gap);
      placed.forEach((t) => {
        if (!isUnstamped(t)) this.place(m, t);
      });
      // The stream owns the newest block the catch-up read filled, and closes it as
      // complete once it moves past.
      const newest = this.store.newestBlock(key);
      if (this.store.open(key) == null && Number.isFinite(newest))
        this.store.join(this.store.raw(key, newest));
      if (gap !== -1) {
        this.waitMember(m);
        // The next read starts at the block of an unread sample, so it needs no wait.
        const unread = !isUnstamped(held[gap]);
        m.fresh = !unread;
        held.slice(unread ? gap : gap + 1).forEach((t) => m.hold(t));
      }
    });
    return this.drain();
  }

  /**
   * Writes the series of joined channels in a streamed frame, holding those of members
   * that wait. A joined member waits again on a series the frame holds no stamps for,
   * and on one with a sample of a block before its catch-up read that no read covers,
   * when the block is in use. A sample of such a block that is not in use stays out of
   * the store, as do other channels' series.
   * @param timeOf - Returns the stamps the frame holds for a series.
   * @returns the clocks of the joins that wait.
   */
  write(frame: Map<channel.Key, Series[]>, timeOf: TimeOf): Set<number> {
    const stamped = new Stamped();
    // A joined clock channel places its own stamps, in any frame order.
    frame.forEach((series, ch) => {
      if (this.members.get(ch)?.joined !== true) return;
      for (const s of series) if (s.clock === ch) stamped.add(ch, s);
    });
    frame.forEach((series, ch) => {
      const m = this.members.get(ch) ?? this.joinFirst(ch, series);
      if (m == null) return;
      for (const s of series) {
        const t: Timed = { series: s, time: s.clock === ch ? s : timeOf(s) };
        // The member's open block claims none of the span of a series with no stamps.
        if (m.joined && isUnstamped(t)) this.waitMember(m);
        else if (m.joined && this.awaitedTile(m, t) != null) {
          this.waitMember(m);
          m.fresh = false;
          m.hold(t);
        } else if (m.joined) this.place(m, t, stamped);
        else m.hold(t);
      }
    });
    return this.drain();
  }

  /**
   * Drops the cached samples of the channel over the time range, or of every channel
   * when the channel is null. A channel waits for a new catch-up read when the span
   * touches a block that only its join fills: its open block, or one from the block of
   * the commit point on. A channel that waits when the stream missed its samples begins
   * its wait again, since its read in flight began before the span dropped.
   * @returns the clocks of the joins that wait.
   */
  invalidate(
    ch: channel.Key | null = null,
    tr: TimeRange = TimeRange.MAX,
    missed = false,
  ): Set<number> {
    if (ch == null) this.members.forEach((m) => this.waitMember(m));
    else {
      const m = this.members.get(ch);
      const { start } = grid.tileRange({
        level: cacheBlock.RAW_LEVEL,
        tile: cacheBlock.rawTile(this.store.commitPoint(ch)),
      });
      if (
        m != null &&
        ((missed && !m.joined) ||
          tr.end.after(start) ||
          this.store.open(ch)?.range.overlapsWith(tr) === true)
      )
        this.waitMember(m);
    }
    this.store.invalidate(ch, tr, missed);
    return this.drain();
  }

  /**
   * Closes the channel's open block. Call it when the stream stops delivering the
   * channel. A joined channel waits for a new catch-up read.
   * @returns the clocks of the joins that wait.
   */
  flush(ch: channel.Key): Set<number> {
    const m = this.members.get(ch);
    if (m != null) this.waitMember(m);
    this.store.flush(ch);
    return this.drain();
  }

  /** Drops every join. */
  close(): void {
    this.joins.clear();
    this.members.clear();
    this.unclocked.clear();
    this.waits.clear();
  }

  // Adds the channel to the join of the clock, with the joins it made before its clock
  // was known.
  private enlist(ch: channel.Key, clock: number): Member {
    this.store.setClock(ch, clock);
    const j = map.getOrInsert(this.joins, clock, () => new Join(clock));
    const m = map.getOrInsert(j.members, ch, () => new Member(ch, j, ++this.lastWait));
    this.members.set(ch, m);
    m.refs += this.unclocked.get(ch) ?? 0;
    this.unclocked.delete(ch);
    return m;
  }

  // Joins a channel with no known clock to the clock of its first streamed series. Its
  // catch-up read starts from the block of that series, which the member holds.
  private joinFirst(ch: channel.Key, series: Series[]): Member | undefined {
    if (!this.unclocked.has(ch)) return undefined;
    const clock = series.find((s) => s.clock !== 0)?.clock;
    if (clock == null) return undefined;
    const m = this.enlist(ch, clock);
    this.waits.add(clock);
    return m;
  }

  private drain(): Set<number> {
    const waits = new Set(this.waits);
    this.waits.clear();
    return waits;
  }

  // Sends the member back to wait for a catch-up read.
  private waitMember(m: Member): void {
    m.joined = false;
    m.wait = ++this.lastWait;
    if (this.store.open(m.key)?.joined === true) this.store.flush(m.key);
    this.waits.add(m.join.clock);
  }

  // Returns true when no read covers the member's block at the tile up to its streamed
  // sample at first, which is before the time from. An open block claims its whole
  // span, so the sample would hide the ones before it.
  private isUnread(m: Member, tile: number, first: bigint, from = m.from): boolean {
    if (first >= from) return false;
    const block = this.store.findRaw(m.key, tile);
    if (block == null) return true;
    return !block.joined && block.coveredEnd.valueOf() < first;
  }

  // Returns the first unread block before the time from that a sample of the series is
  // in and that a window or a read holds, as from a writer that lags the commit point.
  // The read in flight can miss the sample.
  private awaitedTile(m: Member, t: Timed, from = m.from): number | undefined {
    if (t.time == null || t.time.length === 0 || BigInt(t.time.data[0]) >= from)
      return undefined;
    const { series, time } = unrepeated(m, t);
    if (time == null || time.length === 0) return undefined;
    const tiles = [...cacheBlock.split([series], [time])]
      .filter(([tile, { timestamps }]) =>
        this.isUnread(m, tile, BigInt(timestamps[0].data[0]), from),
      )
      .map(([tile]) => tile)
      .filter((tile) => this.store.findRaw(m.key, tile)?.held === true);
    return tiles.length === 0 ? undefined : Math.min(...tiles);
  }

  // Writes the samples of a streamed series into the raw blocks of their stamps, and
  // the stamps into the blocks of the series' clock. Samples a block holds stay out.
  // So do those of an unread block, which a window reads whole when it needs it.
  private place(m: Member, timed: Timed, stamped = new Stamped()): void {
    const { series: s, time } = unrepeated(m, timed);
    if (time == null || s.length === 0) return;
    const parts = [...cacheBlock.split([s], [time])].sort(([a], [b]) => a - b);
    parts.forEach(([tile, part], i) => {
      const stamps = part.timestamps[0];
      if (this.isUnread(m, tile, BigInt(stamps.data[0]))) return;
      const block = this.store.raw(m.key, tile);
      const p = block.unheld(cacheBlock.withStamps(part.series[0], stamps), stamps);
      if (p.length === 0) {
        // The stream moved past the open block even when a read holds every sample.
        const open = this.store.open(m.key);
        if (open != null && open.tile < tile) this.store.join(block);
        return;
      }
      const skipped = part.series[0].length - p.length;
      const t = stamps.sub(skipped);
      this.store.append(block, p, i === 0 && skipped === 0 && startsRun(s));
      if (s.clock !== m.key && stamped.add(s.clock, t))
        this.store.addStamps(s.clock, t);
      m.fresh = false;
    });
  }
}

// Returns the samples of the series that the member's last catch-up read did not bring.
const unrepeated = (m: Member, t: Timed): Timed => {
  const { series, time } = t;
  if (time == null || time.length === 0 || BigInt(time.data[0]) >= m.readTo) return t;
  const count = cacheBlock.search(time, m.readTo);
  return { series: series.sub(count), time: time.sub(count) };
};

// Returns true when the stream sent the samples of the series with no stamps, as for
// data written apart from its clock.
const isUnstamped = ({ series, time }: Timed): boolean =>
  time == null && series.length > 0;

// Stamped records the stamps that one frame puts in the blocks of each clock, so that
// the channels on one clock add them once.
class Stamped {
  private readonly added = new Map<number, Series[]>();

  // Returns true when the frame has not added these stamps of the clock yet.
  add(clock: number, t: Series): boolean {
    const added = map.getOrInsert(this.added, clock, () => []);
    const { lower, upper } = t.alignmentBounds;
    const holds = (a: Series): boolean =>
      a.alignment <= lower && upper <= a.alignmentBounds.upper;
    if (added.some(holds)) return false;
    added.push(t);
    return true;
  }
}

// Returns the samples of the held series stamped before end, with their time. Samples
// with no stamps stay out unless end is open.
const before = ({ series: s, time }: Timed, end: bigint): Held[] => {
  const stretch = cacheBlock.domainOf(s.alignment);
  if (end === TimeStamp.MAX.valueOf()) return [{ series: s, time, stretch }];
  if (time == null) return [];
  const count = cacheBlock.search(time, end);
  if (count === s.length) return [{ series: s, time, stretch }];
  if (count === 0) return [];
  const timeRange = s.timeRange.isZero
    ? s.timeRange
    : new TimeRange(s.timeRange.start, new TimeStamp(end));
  return [
    {
      series: cacheBlock.derive(s.sub(0, count), { timeRange }),
      time: time.sub(0, count),
      stretch,
    },
  ];
};
