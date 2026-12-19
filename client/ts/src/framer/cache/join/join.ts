// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, map, Series, TimeRange, TimeStamp } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import type { store as cacheStore } from "@/framer/cache/store";
import { status } from "@/status";

// A run of a streamed index series' samples that falls in one raw block. The offset is
// the block offset of the run's first sample. The samples from fresh on are new to the
// block.
interface Run {
  from: number;
  to: number;
  block: number;
  offset: number;
  fresh: number;
}

// A streamed index series and the blocks its samples went into.
interface Mapped {
  series: Series;
  runs: Run[];
}

// The positions [from, to) of an index series that fall in one raw block, and the block
// offset of the first.
interface Span {
  block: number;
  from: number;
  to: number;
  offset: number;
}

// The positions [pos, pos + length) of a remembered index series that hold the Core
// alignments of the samples [at, at + length) of a data series.
interface Part {
  mapped: Mapped;
  pos: number;
  at: number;
  length: number;
}

// Returns the spans of the positions [pos, end) of an index series, one per run.
const spansOf = (runs: Run[], pos: number, end: number): Span[] =>
  runs
    .filter((r) => r.to > pos && r.from < end)
    .map((r) => {
      const from = Math.max(r.from, pos);
      return {
        block: r.block,
        from,
        to: Math.min(r.to, end),
        offset: r.offset + (from - r.from),
      };
    });

// Returns true when the streamed series starts at the first sample a writer wrote.
const startsRun = (s: Series): boolean => cacheBlock.offsetOf(s.alignment) === 0;

// A held series takes its Core alignment past every block alignment, so the x and y of
// a waiting join still pair.
const HELD_ALIGNMENT = 1n << 62n;

/** A member of a join that waits for a catch-up read, and the wait it is in. */
export interface Wait {
  key: channel.Key;
  wait: number;
}

// The streamed series a join keeps: index series, so the data series of later frames
// find their block offsets, and the series a member holds while it waits.
const RECENT = 1024;

// Appends the item, keeping at least the newest RECENT items. The oldest leave in bulk,
// so an append costs O(1) amortized.
const keep = <T>(list: T[], item: T): T[] => {
  list.push(item);
  return list.length < 2 * RECENT ? list : list.slice(-RECENT);
};

class Member {
  joined = false;
  // held holds streamed series while the member waits for its catch-up read. The
  // oldest leave past a cap, since the catch-up read fetches their span anyway.
  held: Series[] = [];
  refs = 0;
  // from is the first raw block the member's catch-up read must fetch, when known.
  from: number | null = null;
  // fresh is true from a landing until the member places a streamed sample.
  fresh = false;

  constructor(
    readonly key: channel.Key,
    readonly join: Join,
    // wait numbers the member's wait among the waits of every member, so a landing
    // knows the wait its read began in.
    public wait: number,
  ) {}

  take(): Series[] {
    const { held } = this;
    this.held = [];
    return held;
  }

  hold(s: Series): void {
    this.held = keep(this.held, s);
  }
}

class Join {
  readonly members = new Map<channel.Key, Member>();
  readonly indexMember: Member;
  private recent: Mapped[] = [];

  constructor(
    readonly index: channel.Key,
    wait: number,
  ) {
    this.indexMember = new Member(index, this, wait);
    this.members.set(index, this.indexMember);
  }

  remember(mapped: Mapped): void {
    this.recent = keep(this.recent, mapped);
  }

  // Returns the remembered index series that holds the Core alignment, and the
  // alignment's position in it.
  locate(alignment: bigint): { mapped: Mapped; pos: number } | null {
    for (let i = this.recent.length - 1; i >= 0; i--) {
      const mapped = this.recent[i];
      const pos = alignment - mapped.series.alignment;
      if (pos >= 0n && pos < BigInt(mapped.series.length))
        return { mapped, pos: Number(pos) };
    }
    return null;
  }

  // Returns the parts of the remembered index series that hold the Core alignments of
  // the series' samples, in order, or null when one of them has none.
  cover(s: Series): Part[] | null {
    const parts: Part[] = [];
    for (let at = 0; at < s.length;) {
      const found = this.locate(s.alignment + BigInt(at));
      if (found == null) return null;
      const length = Math.min(s.length - at, found.mapped.series.length - found.pos);
      parts.push({ ...found, at, length });
      at += length;
    }
    return parts;
  }

  // Returns true when the series ends before every remembered index series of its
  // stretch. Alignments order samples only inside one stretch.
  precedes(s: Series): boolean {
    const stretch = cacheBlock.domainOf(s.alignment);
    const first = this.recent.find(
      (m) => cacheBlock.domainOf(m.series.alignment) === stretch,
    );
    return first != null && s.alignment + BigInt(s.length) <= first.series.alignment;
  }
}

/** A streamed series that a join holds, with its time and stretch. */
export interface Held {
  series: Series;
  /**
   * The stamps of the series' samples, with the same length. Undefined while the join
   * holds no index sample for one of them.
   */
  time?: Series;
  /** The domain of the series' Core alignment. */
  stretch: bigint;
}

/**
 * Joins the streams of joined channels to their raw blocks in the store. A join holds
 * the streamed series of its index channel and of the data channels on it while it
 * catches up with a read. Then index samples get block offsets in time order, and data
 * samples take the offsets of the index samples that share their Core alignment, from
 * the same frame or an earlier one. A data series that starts past its block's samples
 * follows a pause, and leaves a hole. Dropped frames and changes to the history of an
 * open block reach the join as invalidations, which send it back to wait. Every method
 * that can do so returns the index channels of the joins that wait.
 */
export class Joins {
  private readonly joins = new Map<channel.Key, Join>();
  private readonly members = new Map<channel.Key, Member>();
  private readonly waits = new Set<channel.Key>();
  private lastWait = 0;
  // Copies of held series at the alignments they draw at, so each read returns the
  // same objects.
  private readonly copies = new WeakMap<Series, Series>();
  private readonly pieces = new WeakMap<Series, Held[]>();

  constructor(private readonly store: cacheStore.Store) {}

  /**
   * Adds the channel and its index to the join of the index. Each new member waits for
   * a catch-up read.
   */
  join(ch: channel.Key, index: channel.Key): void {
    const j = map.getOrInsert(
      this.joins,
      index,
      () => new Join(index, ++this.lastWait),
    );
    this.addMember(j, index);
    if (ch !== index) this.addMember(j, ch);
  }

  /** Removes the channel and its index from the join, undoing one call to join. */
  leave(ch: channel.Key, index: channel.Key): void {
    const j = this.joins.get(index);
    if (j == null) return;
    if (ch !== index) this.removeMember(j, ch);
    this.removeMember(j, index);
    if (j.members.size === 0) this.joins.delete(index);
  }

  /** @returns true when the channel is in a join. */
  has(ch: channel.Key): boolean {
    return this.members.has(ch);
  }

  /** @returns the members of the index's join that wait for a catch-up read. */
  waiting(index: channel.Key): Wait[] {
    const j = this.joins.get(index);
    if (j == null) return [];
    return [...j.members.values()]
      .filter((m) => !m.joined)
      .map((m) => ({ key: m.key, wait: m.wait }));
  }

  /**
   * @returns the streamed series that the channel's join holds for it while it waits
   * for a catch-up read, in alignments where x and y pair, each with its time. Once the
   * index joins, they take the block offsets of their index samples.
   * @param end - The series hold only the samples whose index samples are stamped
   * before end.
   */
  held(ch: channel.Key, end: TimeStamp = TimeStamp.MAX): Held[] {
    const m = this.members.get(ch);
    if (m == null) return [];
    const j = m.join;
    const before = (s: Series): Series[] => this.before(j, s, end.valueOf());
    if (!j.indexMember.joined)
      return m.held.flatMap(before).map((s) => {
        const series = this.copy(s);
        return {
          series,
          time: m === j.indexMember ? series : this.heldTime(j, s),
          stretch: cacheBlock.domainOf(s.alignment),
        };
      });
    if (m.joined) return [];
    return m.held.flatMap(before).flatMap((s) => this.cut(j, s));
  }

  /** @returns true when the channel's join has caught up with its stream. */
  joined(ch: channel.Key): boolean {
    const m = this.members.get(ch);
    return m != null && m.joined && m.join.indexMember.joined;
  }

  /**
   * @returns true when the channel's last landing placed no streamed sample before the
   * channel waited again, which means the landing failed to join it.
   */
  bounced(ch: channel.Key): boolean {
    const m = this.members.get(ch);
    return m != null && !m.joined && m.fresh;
  }

  /**
   * @returns the first raw block a catch-up read of the channel must fetch: the block
   * of samples its read missed, of its first held sample, or of at, whichever is first.
   * A stream drop never moves it back, since windows read the raw blocks they need
   * before it.
   */
  catchUpFrom(ch: channel.Key, at: TimeStamp): number {
    let from = cacheBlock.rawTile(at);
    const m = this.members.get(ch);
    if (m == null) return from;
    if (m.from != null) from = Math.min(from, m.from);
    const first = m.held.find((s) => s.length > 0);
    if (first == null) return from;
    if (m === m.join.indexMember)
      return Math.min(from, cacheBlock.rawTile(new TimeStamp(first.data[0])));
    if (first.timeRange.isZero) return from;
    return Math.min(from, cacheBlock.rawTile(first.timeRange.start));
  }

  /**
   * Marks the members of the index's join as caught up, and writes the series they held
   * in the order they arrived. A member that waited again since its wait began stays
   * waiting, since its read can miss samples the stream skipped.
   * @param waits - The waits the catch-up reads began in.
   * @param historyless - True when the members have no history to read.
   * @returns the index channels of the joins that wait.
   */
  landed(index: channel.Key, waits: Wait[], historyless = false): Set<channel.Key> {
    const j = this.joins.get(index);
    if (j == null) return this.drain();
    waits.forEach(({ key, wait }) => {
      const m = j.members.get(key);
      if (m == null || m.wait !== wait) return;
      m.joined = true;
      this.store.setHistoryless(key, historyless);
      m.from = null;
      m.fresh = true;
    });
    const im = j.indexMember;
    if (!im.joined) return this.drain();
    this.writeIndex(j, im.take());
    // The join numbers the next index sample after the newest one stored, so the store
    // must keep that block until the sample arrives.
    const newest = this.store.newestBlock(j.index);
    if (im.joined && this.store.open(j.index) == null && Number.isFinite(newest))
      this.store.join(this.store.raw(j.index, newest));
    j.members.forEach((m) => {
      if (m !== im && m.joined) this.writeData(m, m.take());
    });
    return this.drain();
  }

  /**
   * Writes the series of joined channels in a streamed frame, holding those of members
   * that wait. Other channels' series stay out of the store.
   * @returns waiting, the index channels of the joins that wait, and refused, each data
   * channel whose series in the frame include one that does not pair with the time of
   * its index, with its error status. A refused channel's series stay out of the store.
   */
  write(frame: Map<channel.Key, Series[]>): {
    waiting: Set<channel.Key>;
    refused: Map<channel.Key, status.Status>;
  } {
    frame.forEach((series, ch) => {
      const j = this.joins.get(ch);
      if (j != null) this.writeIndex(j, series);
    });
    const refused = new Map<channel.Key, status.Status>();
    frame.forEach((series, ch) => {
      const m = this.members.get(ch);
      if (m == null || this.joins.has(ch)) return;
      if (series.every((s) => s.clock === m.join.index)) this.writeData(m, series);
      else refused.set(ch, this.unpaired(ch, m.join.index));
    });
    return { waiting: this.drain(), refused };
  }

  // Returns the error status of data channel ch, whose samples do not pair with the
  // time of its index. A channel the store has no name for goes by its key.
  private unpaired(ch: channel.Key, index: channel.Key): status.Status {
    const name = this.store.nameOf(ch) ?? ch.toString();
    const indexName = this.store.nameOf(index);
    const of =
      indexName == null ? "its index channel" : `its index channel ${indexName}`;
    return status.create({
      variant: "error",
      name,
      message: "Samples do not pair with time",
      description: `Channel ${name} has samples that do not pair with the time of ${of}.`,
    });
  }

  /**
   * Drops the cached samples of the channel over the time range, or of every channel
   * when the channel is null. A joined channel whose open block the span touches waits
   * for a new catch-up read. A channel that waits when the stream missed its samples
   * begins its wait again, since its read in flight began before the span dropped.
   * @returns the index channels of the joins that wait.
   */
  invalidate(
    ch: channel.Key | null = null,
    tr: TimeRange = TimeRange.MAX,
    missed = false,
  ): Set<channel.Key> {
    if (ch == null) this.joins.forEach((j) => this.waitJoin(j));
    else {
      const m = this.members.get(ch);
      const open = this.store.open(ch);
      if (
        m != null &&
        ((missed && !this.joined(ch)) ||
          (open?.joined === true && open.range.overlapsWith(tr)))
      )
        this.waitMember(m);
    }
    this.store.invalidate(ch, tr, missed);
    return this.drain();
  }

  /**
   * Closes the channel's open block. Call it when the stream stops delivering the
   * channel. A joined channel waits for a new catch-up read.
   * @returns the index channels of the joins that wait.
   */
  flush(ch: channel.Key): Set<channel.Key> {
    const m = this.members.get(ch);
    if (m != null) this.waitMember(m);
    this.store.flush(ch);
    return this.drain();
  }

  /** Drops every join. */
  close(): void {
    this.joins.clear();
    this.members.clear();
    this.waits.clear();
  }

  private drain(): Set<channel.Key> {
    const waits = new Set(this.waits);
    this.waits.clear();
    return waits;
  }

  private addMember(j: Join, ch: channel.Key): void {
    const m = map.getOrInsert(j.members, ch, () => new Member(ch, j, ++this.lastWait));
    this.members.set(ch, m);
    m.refs++;
  }

  private removeMember(j: Join, ch: channel.Key): void {
    const m = j.members.get(ch);
    if (m == null || --m.refs > 0) return;
    this.store.flush(ch);
    j.members.delete(ch);
    this.members.delete(ch);
  }

  // Sends the member back to wait for a catch-up read. The index member takes the
  // whole join with it.
  private waitMember(m: Member): void {
    const j = m.join;
    if (m === j.indexMember) j.members.forEach((other) => this.unjoin(other));
    else this.unjoin(m);
    this.waits.add(j.index);
  }

  private waitJoin(j: Join): void {
    this.waitMember(j.indexMember);
  }

  private unjoin(m: Member): void {
    m.joined = false;
    m.wait = ++this.lastWait;
    if (this.store.open(m.key)?.joined === true) this.store.flush(m.key);
  }

  private copy(s: Series): Series {
    let copy = this.copies.get(s);
    if (copy != null) return copy;
    const { data, dataType, sampleOffset, timeRange, clock } = s;
    copy = new Series({
      data,
      dataType,
      sampleOffset,
      timeRange,
      alignment: HELD_ALIGNMENT + s.alignment,
      clock,
      trusted: true,
    });
    this.copies.set(s, copy);
    return copy;
  }

  // Returns the samples of the held series whose index samples at the same Core
  // alignment are stamped before end. Samples with no index sample yet stay out.
  private before(j: Join, s: Series, end: bigint): Series[] {
    if (end === TimeStamp.MAX.valueOf()) return [s];
    let count = 0;
    while (count < s.length) {
      const at = this.timesAt(j, s.alignment + BigInt(count));
      if (at == null) break;
      const left = at.times.length - at.pos;
      const kept = cacheBlock.search(at.times, end, at.pos) - at.pos;
      count += Math.min(kept, s.length - count);
      if (kept < left) break;
    }
    if (count === s.length) return [s];
    if (count === 0) return [];
    const { start } = s.timeRange;
    const sub = s.sub(0, count);
    return [
      new Series({
        data: sub.data,
        dataType: sub.dataType,
        sampleOffset: sub.sampleOffset,
        timeRange: s.timeRange.isZero ? s.timeRange : new TimeRange(start, end),
        alignment: s.alignment,
        clock: s.clock,
        trusted: true,
      }),
    ];
  }

  // Returns the streamed index series that holds the Core alignment, and the
  // alignment's position in it: a held one while the index waits.
  private timesAt(j: Join, alignment: bigint): { times: Series; pos: number } | null {
    if (j.indexMember.joined) {
      const at = j.locate(alignment);
      return at == null ? null : { times: at.mapped.series, pos: at.pos };
    }
    const times = j.indexMember.held.findLast(
      (t) => t.alignment <= alignment && alignment < t.alignment + BigInt(t.length),
    );
    return times == null ? null : { times, pos: Number(alignment - times.alignment) };
  }

  // Returns the stamps of a held data series from the index series that the join holds
  // at its Core alignments, or undefined while it holds none for some of them.
  private heldTime(j: Join, s: Series): Series | undefined {
    const parts: Series[] = [];
    let at = 0;
    do {
      const found = this.timesAt(j, s.alignment + BigInt(at));
      if (found == null) return undefined;
      const length = Math.min(s.length - at, found.times.length - found.pos);
      parts.push(found.times.sub(found.pos, found.pos + length));
      at += length;
    } while (at < s.length);
    if (parts.length === 1) return parts[0];
    const data = new BigInt64Array(s.length);
    parts.reduce((i, p) => {
      data.set(p.data as BigInt64Array, i);
      return i + p.length;
    }, 0);
    return new Series({
      data,
      dataType: DataType.TIMESTAMP,
      timeRange: new TimeRange(parts[0].timeRange.start, parts.at(-1)!.timeRange.end),
      alignment: s.alignment,
      clock: j.index,
    });
  }

  // Cuts a held data series into pieces at the block offsets of the index samples that
  // share their Core alignment, or none before the join takes those samples.
  private cut(j: Join, s: Series): Held[] {
    const cached = this.pieces.get(s);
    if (cached != null) return cached;
    const parts = j.cover(s);
    if (parts == null) {
      // The join forgot the index series of a series that precedes the ones it keeps.
      if (j.precedes(s)) this.pieces.set(s, []);
      return [];
    }
    const held = parts.flatMap(({ mapped: { series: times, runs }, pos, at, length }) =>
      spansOf(runs, pos, pos + length).map(({ block, from, to, offset }) => ({
        series: piece(s, at + from - pos, at + to - pos, times, from, block, offset),
        time: times.sub(from, to),
        stretch: cacheBlock.domainOf(s.alignment),
      })),
    );
    this.pieces.set(s, held);
    return held;
  }

  private writeIndex(j: Join, series: Series[]): void {
    const im = j.indexMember;
    for (const s of series) {
      if (!im.joined) {
        im.hold(s);
        continue;
      }
      const runs = this.runs(j.index, s);
      const fresh = runs.filter((r) => r.fresh < r.to);
      for (const { from, fresh: at, to, block, offset } of fresh)
        this.append(
          this.store.raw(j.index, block),
          s,
          piece(s, at, to, s, at, block, offset + at - from),
          at === 0 && startsRun(s),
        );
      if (fresh.length > 0) im.fresh = false;
      j.remember({ series: s, runs });
    }
  }

  // Splits an index series into the runs of each raw block. Samples stamped after the
  // newest one a block holds are fresh, even when a read claimed coverage past them.
  private runs(index: channel.Key, s: Series): Run[] {
    const runs: Run[] = [];
    for (let lo = 0; lo < s.length;) {
      const b = cacheBlock.rawTile(new TimeStamp(s.data[lo]));
      const end = grid
        .tileRange({ level: cacheBlock.RAW_LEVEL, tile: b })
        .end.valueOf();
      const hi = cacheBlock.search(s, end, lo);
      const block = this.store.raw(index, b);
      const newest = newestOf(block);
      const fresh = Math.max(lo, cacheBlock.search(s, newest.end, lo));
      runs.push({
        from: lo,
        to: hi,
        block: b,
        // A run the block holds in full can sit before the block's newest samples.
        offset:
          fresh === hi ? block.offsetAt(BigInt(s.data[lo])) : newest.count - fresh + lo,
        fresh,
      });
      lo = hi;
    }
    return runs;
  }

  private writeData(m: Member, series: Series[]): void {
    const j = m.join;
    for (const s of series) {
      if (!m.joined || !j.indexMember.joined) {
        m.hold(s);
        continue;
      }
      const parts = j.cover(s);
      // The stream carried the series before its index, and the catch-up read fetched
      // its span.
      if (parts == null && j.precedes(s)) continue;
      if (parts == null || !this.place(m, s, parts)) {
        this.waitMember(m);
        m.hold(s);
      }
    }
  }

  // Appends a piece of the streamed series to the block, in the series' stretch.
  private append(block: cacheBlock.Raw, s: Series, p: Series, newRun: boolean): void {
    block.mark({ series: p, stretch: cacheBlock.domainOf(s.alignment) });
    this.store.append(block, p, newRun);
  }

  // Writes the samples of a data series into the blocks its index samples went into. A
  // series that starts past its blocks' samples follows a pause, and leaves a hole. A
  // hole at the member's first placement after a landing holds samples the read missed
  // and the stream did not carry, as when the Core committed the index past the
  // channel, so it returns false.
  private place(m: Member, s: Series, parts: Part[]): boolean {
    const pieces: Array<{ block: cacheBlock.Raw; p: Series; newRun: boolean }> = [];
    // The count of each block once the pieces before land.
    const counts = new Map<number, number>();
    for (const { mapped, pos, at, length } of parts)
      for (const span of spansOf(mapped.runs, pos, pos + length)) {
        const block = this.store.raw(m.key, span.block);
        let { from, offset } = span;
        const { to } = span;
        const held = (counts.get(span.block) ?? block.count(s.clock)) - offset;
        if (held >= to - from) continue;
        if (held > 0) {
          from += held;
          offset += held;
        } else if (held < 0 && m.fresh && !this.store.isHistoryless(m.key)) {
          m.from = Math.min(m.from ?? span.block, span.block);
          return false;
        }
        counts.set(span.block, offset + to - from);
        pieces.push({
          block,
          p: piece(
            s,
            at + from - pos,
            at + to - pos,
            mapped.series,
            from,
            span.block,
            offset,
          ),
          newRun: at === 0 && from === pos && startsRun(s),
        });
      }
    if (pieces.length === 0) return true;
    pieces.forEach(({ block, p, newRun }) => this.append(block, s, p, newRun));
    m.fresh = false;
    return true;
  }
}

// Returns the end of the span of the newest sample of an index channel's block, and the
// block offset after it. A block that holds none gives its start and offset 0.
const newestOf = (block: cacheBlock.Raw): { end: bigint; count: number } => {
  const live = block.buffer?.leadingBuffer;
  const newest = live != null && live.length > 0 ? live : block.fetched.at(-1);
  if (newest == null || newest.length === 0)
    return { end: block.range.start.valueOf(), count: 0 };
  return {
    end: BigInt(newest.data[newest.length - 1]) + 1n,
    count: cacheBlock.offsetOf(newest.alignment) + newest.length,
  };
};

// Returns the samples [from, to) of the series with block alignment and the time range
// of the index samples in times at the same positions.
const piece = (
  s: Series,
  from: number,
  to: number,
  times: Series,
  timesFrom: number,
  block: number,
  offset: number,
): Series => {
  const sub = s.sub(from, to);
  const start = BigInt(times.data[timesFrom]);
  const end = BigInt(times.data[timesFrom + (to - from) - 1]) + 1n;
  return new Series({
    data: sub.data,
    dataType: sub.dataType,
    sampleOffset: sub.sampleOffset,
    timeRange: new TimeRange(start, end),
    alignment: cacheBlock.alignmentOf(block, offset),
    clock: s.clock,
    trusted: true,
  });
};
