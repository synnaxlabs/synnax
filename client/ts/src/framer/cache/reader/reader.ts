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
  type destructor,
  errors,
  type Reduction,
  scheduler,
  type Series,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { isConnectionError, NotFoundError, UnexpectedError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter";
import { block as cacheBlock } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { DEFAULT_BATCH_DEBOUNCE } from "@/framer/cache/reader/shared";
import type { store as cacheStore } from "@/framer/cache/store";
import type { Frame } from "@/framer/frame";

/**
 * Reads a telemetry frame from the Core, reduced when a reduction is given. The frame
 * holds the time of each clock that its series name, as a client read does.
 */
export interface Remote {
  (tr: TimeRange, keys: channel.Key[], reduction?: Reduction): Promise<Frame>;
}

export const DEFAULT_FETCH_TIMEOUT = TimeSpan.seconds(30);

/**
 * @returns the answer of the call. A late answer never resumes the caller, so it
 * changes no block.
 * @throws {Unreachable} if the call, which name describes, outlasts the timeout.
 */
export const withDeadline = async <T>(
  call: Promise<T>,
  timeout: TimeSpan,
  name: string,
): Promise<T> =>
  await sync.withTimeout(
    call,
    timeout,
    () => new Unreachable({ message: `${name} timed out after ${timeout.toString()}` }),
  );

/**
 * Samples stamped this close to a fetch may commit after it answers, so a fetch never
 * marks them as covered.
 */
export const COMMIT_MARGIN = TimeSpan.seconds(1);

/**
 * The margin of a calculated channel. A later input can still add, drop, or change an
 * output for 1.5 s, and for 1.5 s more with each calculation that the channel reads
 * through. The margin is proven for three levels of calculations.
 */
export const CALCULATION_COMMIT_MARGIN = COMMIT_MARGIN.add(
  TimeSpan.milliseconds(3 * 1500),
);

// A request to fill a read's raw block up to at least end. A catch-up request trusts
// the read up to the channel's newest sample, since the stream acked the channel before
// it.
interface Request {
  block: cacheBlock.Raw;
  end: TimeStamp;
  catchUp: boolean;
  // The blocks the read filled, which a catch-up keeps until its caller releases them.
  pinned?: Set<cacheBlock.Raw>;
}

// One Core read from start to end over the blocks first to last, shared by every
// channel whose blocks need that span. A catch-up read ends at TimeStamp.MAX, and fills
// the blocks after last that hold the channel's newer samples.
interface Group {
  first: number;
  last: number;
  start: TimeStamp;
  end: TimeStamp;
  catchUp: boolean;
  entries: Array<scheduler.BatcherEntry<Request>>;
}

export interface Props {
  /** Reads data from the Core. */
  readRemote: Remote;
  /** Retrieves each channel a fetch reads, which the store records. */
  retrieveChannels: ChannelRetriever;
  /** Caches fetched blocks, and holds the blocks the stream writes into. */
  store: cacheStore.Store;
  /**
   * Batches read requests to the Core to cut traffic. Later reads do not extend the
   * window, so it is also the longest wait before a batch fires.
   * @default TimeSpan.milliseconds(50)
   */
  batchDebounce?: TimeSpan;
  /**
   * Deadline for each Core call of a fetch. A call that does not settle within it
   * rejects the reads it serves with an Unreachable error, and its late answer changes
   * no block.
   * @default TimeSpan.seconds(30)
   */
  fetchTimeout?: TimeSpan;
  /**
   * The current time on the Core's clock, which stamps every sample.
   * @default TimeStamp.now
   */
  now?: () => TimeStamp;
}

/**
 * Reads raw telemetry through raw blocks of the store. A read fetches the blocks it
 * needs from the end of their coverage, with the time of each clock its series name,
 * in one Core read for each run of adjacent blocks. Fetched series split at block
 * edges and keep the Core's alignment. A fetch failure rejects only the reads that
 * wait on it.
 */
export class Reader {
  private readonly props: Required<Omit<Props, "batchDebounce">>;
  private readonly batcher: scheduler.Batcher<Request>;
  private closed = false;

  constructor(props: Props) {
    const {
      readRemote,
      retrieveChannels,
      store,
      batchDebounce = DEFAULT_BATCH_DEBOUNCE,
      fetchTimeout = DEFAULT_FETCH_TIMEOUT,
      now = () => TimeStamp.now(),
    } = props;
    this.props = { readRemote, retrieveChannels, store, fetchTimeout, now };
    this.batcher = new scheduler.Batcher({
      interval: batchDebounce,
      exec: async (entries) => await this.batchRead(entries),
    });
  }

  /**
   * Fetches the channel's raw blocks over the time range that their samples do not
   * cover yet. Settles once every fetch lands.
   * @throws {UnexpectedError} if the reader is closed while the fill is pending, or if
   * the read brings a series with no time for its clock.
   * @throws {Unreachable} if a fetch serving the fill exceeds the fetch timeout.
   * @throws {NotFoundError} if the channel does not exist.
   */
  async fill(tr: TimeRange, ch: channel.Key): Promise<void> {
    if (this.closed) throw new UnexpectedError("telemetry reader is closed");
    const blocks = grid
      .tiles(tr, this.props.store.rawLevel)
      .map((i) => this.props.store.raw(ch, i));
    const waits: Array<Promise<void>> = [];
    for (const b of blocks) {
      if (b.covers(tr)) continue;
      waits.push(
        b.pending ??
          this.enqueue({
            block: b,
            end: TimeStamp.min(tr.end, b.range.end),
            catchUp: false,
          }),
      );
    }
    // The fill settles after its last fetch, and its first failure wins.
    let failure: Error | undefined;
    await Promise.all(
      waits.map(async (w) => {
        try {
          await w;
        } catch (e) {
          failure ??= errors.fromUnknown(e);
        }
      }),
    );
    if (failure != null) throw failure;
  }

  /**
   * Fetches the channel's samples from the coverage end of raw block first onward into
   * the blocks that hold them, and trusts every sample the read returns. Its cost grows
   * with the blocks that hold samples, not with the span to now. Call it only after the
   * stream acked the channel, so the stream delivers every sample the read misses. The
   * store keeps the blocks the read fills until the returned destructor runs, so the
   * join finds the samples the stream's samples follow.
   * @throws {UnexpectedError} if the reader is closed while the read is pending, or if
   * the read brings a series with no time for its clock.
   * @throws {Unreachable} if the fetch exceeds the fetch timeout.
   * @throws {NotFoundError} if the channel does not exist.
   */
  async catchUp(ch: channel.Key, first: number): Promise<destructor.Destructor> {
    if (this.closed) throw new UnexpectedError("telemetry reader is closed");
    const { store } = this.props;
    const block = store.raw(ch, first);
    const pinned = new Set<cacheBlock.Raw>();
    const release = (): void => store.repin(pinned, new Set());
    try {
      await this.batcher.enqueue({ block, end: TimeStamp.MAX, catchUp: true, pinned });
    } catch (e) {
      release();
      throw errors.fromUnknown(e);
    }
    return release;
  }

  private enqueue(req: Request): Promise<void> {
    return this.props.store.hold(req.block, this.batcher.enqueue(req));
  }

  private async batchRead(
    entries: Array<scheduler.BatcherEntry<Request>>,
  ): Promise<void> {
    const pending = entries.filter((entry) => {
      const { block, end } = entry.req;
      // A fetch that landed while the request waited may have covered it, and a joined
      // block takes its samples from the stream.
      if (!block.joined && block.coveredEnd.before(end)) return true;
      entry.resolve();
      return false;
    });
    const byChannel = Map.groupBy(
      pending,
      ({ req }) => `${req.block.channel}/${req.catchUp}`,
    );
    const groups = new Map<string, Group>();
    byChannel.forEach((pending) =>
      runs(pending).forEach((run) => {
        const key = `${run.first}/${run.last}/${run.start.valueOf()}/${run.catchUp}`;
        const group = groups.get(key);
        if (group == null) groups.set(key, run);
        else {
          for (const e of run.entries) group.entries.push(e);
          group.end = TimeStamp.max(group.end, run.end);
        }
      }),
    );
    await Promise.all([...groups.values()].map(async (g) => await this.fetch(g)));
  }

  // Never throws: every outcome settles the group's entries.
  private async fetch(group: Group): Promise<void> {
    const { entries } = group;
    const tr = new TimeRange(group.start, group.end);
    try {
      const refetch = await this.load(group, tr);
      entries.forEach(({ req, resolve }) => {
        if (!refetch.has(req)) return resolve();
        resolve(this.enqueue(req));
      });
    } catch (err) {
      const byChannel = Map.groupBy(entries, ({ req }) => req.block.channel);
      // One channel's error fails a read of several, so each channel reads again alone
      // and gets its own result.
      if (byChannel.size > 1 && !isConnectionError(err))
        await Promise.all(
          [...byChannel.values()].map(
            async (channelEntries) =>
              await this.fetch({ ...group, entries: channelEntries }),
          ),
        );
      else entries.forEach(({ reject }) => reject(err));
    }
  }

  // Reads the channels over tr, and fills the blocks. A block after the first merges
  // the read with its samples. The first block takes the read only while its coverage
  // ends at the read's start. The stamps that come with each series go into the blocks
  // of its clock. The result holds the requests to fetch again: a first catch-up block
  // that another fetch filled with newest samples it did not trust, and a block whose
  // history changed while the read ran.
  private async load(
    { first, last, start, catchUp, entries }: Group,
    tr: TimeRange,
  ): Promise<Set<Request>> {
    const { readRemote, retrieveChannels, store, now, fetchTimeout } = this.props;
    const startedAt = now();
    const requested = Map.groupBy(
      entries.map(({ req }) => req),
      (req) => req.block.channel,
    );
    const channels = [...requested.keys()];
    const pins = entries.flatMap(({ req }) => (req.pinned == null ? [] : [req.pinned]));
    const refetch = new Set<Request>();
    const payloads = await withDeadline(
      retrieveChannels(channels),
      fetchTimeout,
      `retrieve of channels ${channels.join(", ")}`,
    );
    if (this.closed) return refetch;
    const known = new Set<channel.Key>();
    payloads.forEach((p) => {
      known.add(p.key);
      store.setChannel(p);
    });
    channels.forEach((ch) => {
      if (!known.has(ch)) throw new NotFoundError(`channel ${ch} not found`);
    });
    // rewritten holds the channels whose history changed over the read's blocks while
    // it ran, and null when every channel's did.
    const rewritten = new Set<channel.Key | null>();
    const span = new TimeRange(
      grid.tileRange({ level: store.rawLevel, tile: first }).start,
      tr.end,
    );
    const stopWatching = store.onInvalidate((ch, changed) => {
      if (changed.overlapsWith(span)) rewritten.add(ch);
    });
    let frame: Frame;
    try {
      frame = await withDeadline(
        readRemote(tr, channels),
        fetchTimeout,
        `block read for ${tr.toString()}`,
      );
    } finally {
      stopWatching();
    }
    if (this.closed) return refetch;
    const stale = (k: number): boolean => rewritten.has(null) || rewritten.has(k);
    const stamps: Array<[number, Series]> = [];
    requested.forEach((reqs, key) => {
      const series = frame.get(key).series;
      const times = series.map((s) =>
        s.clock === key ? s : timeOf(store, frame, key, s),
      );
      const clocks = new Set(series.map((s) => s.clock));
      const parts = cacheBlock.split(series, times, store.rawLevel);
      const targets = [...reqs];
      // A catch-up fills the blocks of the newer samples it read.
      parts.forEach((_, i) => {
        if (i > last) targets.push({ block: store.raw(key, i), end: tr.end, catchUp });
      });
      const committed = startedAt.sub(store.commitMargin(key));
      const trusted = catchUp ? newestEnd([...parts.values()], start) : committed;
      // The Core stamps a series with the span of its domain inside the read, so the
      // channel's samples reach seen.
      const seen = series.reduce(
        (end, s) => TimeStamp.max(end, s.timeRange.end),
        TimeStamp.ZERO,
      );
      const rewrote = stale(key) || [...clocks].some((c) => stale(c));
      targets.forEach((r) => {
        const { block } = r;
        if (block.joined) return;
        if (rewrote) {
          refetch.add(r);
          return;
        }
        const from = block.tile === first ? start : block.range.start;
        if (block.tile === first && !block.coveredEnd.equals(from)) {
          if (catchUp) refetch.add(r);
          return;
        }
        const end = TimeStamp.max(from, TimeStamp.min(block.range.end, trusted));
        const part = parts.get(block.tile) ?? NO_PART;
        // An older read can end inside the coverage of a newer one, which then keeps
        // its end and seal.
        if (block.coveredEnd.after(end)) block.fill(part.series, block.coveredEnd);
        else {
          block.fill(part.series, end, clocks);
          block.sealed = !seen.before(end);
        }
        // A pin before the set, since the set can evict the blocks filled before it.
        pins.forEach((pinned) => {
          if (pinned.has(block)) return;
          pinned.add(block);
          store.repin(new Set(), new Set([block]));
        });
        store.set(cacheBlock.rawKey(key, block.tile), block);
        // The stream opens only the newest block of a catch-up, and not even that one
        // when it left the block before the catch-up landed.
        if (r.catchUp && end.after(committed)) store.setProvisional(block);
      });
      if (!rewrote)
        series.forEach((s, i) => {
          if (s.clock !== key) stamps.push([s.clock, times[i]]);
        });
    });
    // The stamps come after every block of the read knows its clocks, so that a held
    // block keeps the stamp blocks of its clocks past the budget, and a clock's channel
    // read with them holds them once.
    stamps.forEach(([clock, t]) => store.addStamps(clock, t));
    return refetch;
  }

  /**
   * Closes the reader, rejecting every pending read with an UnexpectedError. In-flight
   * fetch results are discarded when they arrive.
   */
  async close(): Promise<void> {
    this.closed = true;
    this.batcher.close(new UnexpectedError("telemetry reader is closed"));
  }
}

// Returns the stamps the frame holds for the series of channel ch.
const timeOf = (
  store: cacheStore.Store,
  frame: Frame,
  ch: channel.Key,
  s: Series,
): Series => {
  try {
    return frame.time(s);
  } catch (e) {
    if (!NotFoundError.matches(e)) throw errors.fromUnknown(e);
    const name = store.nameOf(ch);
    throw new UnexpectedError(
      `channel ${name == null ? ch : `${name} (${ch})`} has samples on clock ` +
        `${s.clock}, but the read brought no time for that clock`,
    );
  }
};

const NO_PART: cacheBlock.Part = { timestamps: [], series: [], newestEnd: null };

// Returns the end of the span of the newest sample in the parts, or start when there is
// none.
const newestEnd = (parts: cacheBlock.Part[], start: TimeStamp): TimeStamp =>
  parts.findLast((p) => p.newestEnd != null)?.newestEnd ?? start;

// Splits one channel's pending requests into runs of adjacent blocks that one Core read
// can fill: a run starts at the coverage end of its first block, and every later block
// in it has no coverage.
const runs = (entries: Array<scheduler.BatcherEntry<Request>>): Group[] => {
  const sorted = [...entries].sort((a, b) => a.req.block.tile - b.req.block.tile);
  const out: Group[] = [];
  for (const entry of sorted) {
    const { tile, coveredEnd, range } = entry.req.block;
    const run = out.at(-1);
    const joins =
      run != null &&
      tile <= run.last + 1 &&
      coveredEnd.equals(tile === run.first ? run.start : range.start);
    if (joins) {
      run.last = Math.max(run.last, tile);
      run.end = TimeStamp.max(run.end, entry.req.end, range.end);
      run.entries.push(entry);
    } else
      out.push({
        first: tile,
        last: tile,
        start: coveredEnd,
        end: TimeStamp.max(entry.req.end, range.end),
        catchUp: entry.req.catchUp,
        entries: [entry],
      });
  }
  return out;
};
