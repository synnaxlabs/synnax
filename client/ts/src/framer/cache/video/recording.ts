// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type breaker,
  type destructor,
  isVideoKeyframe,
  MultiSeries,
  type Series,
  Size,
  type StaticWindow,
  sync,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnexpectedError, UnsupportedError } from "@/errors";
import { block } from "@/framer/cache/block";
import { grid } from "@/framer/cache/grid";
import { reader } from "@/framer/cache/reader";
import { LOADING, READ_FAILED, SUCCESS } from "@/framer/cache/status";
import { store } from "@/framer/cache/store";
import { checkType } from "@/framer/cache/video/type";
import { type Frame, heldTime } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { Snapshot } from "@/framer/subscription";
import { status } from "@/status";

// The bytes of recorded video that stay cached for every view, and the most that a view
// reads to find one keyframe.
const BUDGET = Size.megabytes(64);
// Blocks of 1.024 seconds. The usual block holds about 80 MB of a 10 Mbit/s camera.
const LEVEL = 10;
// How far back the first read looks for a keyframe. Most cameras send one each second
// or two.
const LOOK_BACK = TimeSpan.seconds(2);

export interface RecordingsProps
  extends
    Omit<reader.Props, "store" | "batchDebounce">,
    Pick<store.Props, "instrumentation" | "node"> {}

/**
 * The recorded video that views share, apart from the samples of plots: one camera
 * would push all of them out.
 */
export class Recordings {
  readonly store: store.Store;
  readonly reader: reader.Reader;

  constructor({ instrumentation, node, ...props }: RecordingsProps) {
    this.store = new store.Store({
      budget: BUDGET,
      rawLevel: LEVEL,
      now: props.now,
      instrumentation,
      node,
    });
    this.reader = new reader.Reader({
      ...props,
      store: this.store,
      batchDebounce: TimeSpan.ZERO,
    });
  }

  /** Closes the reader and drops the video. */
  async close(): Promise<void> {
    await this.reader.close();
    this.store.close();
  }
}

export interface RecordingProps {
  recordings: Recordings;
  /** Reads the newest count stored samples of each channel in the time range. */
  readLatest: (keys: channel.Key[], count: number, tr: TimeRange) => Promise<Frame>;
  /** Retry behavior for a read that fails. */
  breaker?: breaker.Config;
}

// Stored samples of the channel, and the time of each.
interface Piece {
  series: Series;
  time: Series;
}

const cut = ({ series, time }: Piece, start: number): Piece =>
  start === 0 ? { series, time } : { series: series.sub(start), time: time.sub(start) };

// Returns the position of the first or the last keyframe among the first count samples,
// or -1 when they hold none.
const findKeyframe = (
  series: Series,
  which: "first" | "last",
  count: number = series.length,
): number => {
  let found = -1;
  let i = 0;
  for (const sample of series as Series<Uint8Array<ArrayBuffer>>) {
    if (i === count) break;
    if (isVideoKeyframe(sample)) {
      found = i;
      if (which === "first") break;
    }
    i++;
  }
  return found;
};

// Returns the pieces without the samples that no decoder can take: those between a
// break in the samples and the next keyframe.
const decodable = (pieces: Piece[]): Piece[] => {
  const out: Piece[] = [];
  let next: bigint | null = null;
  for (const piece of pieces) {
    const { alignment, alignmentBounds } = piece.series;
    const start = alignment === next ? 0 : findKeyframe(piece.series, "first");
    next = null;
    if (start === -1) continue;
    out.push(cut(piece, start));
    next = alignmentBounds.upper;
  }
  return out;
};

/**
 * Serves the recorded samples of one video channel over a window: from the keyframe of
 * the last picture at or before its start, to its end. The picture can be much older
 * than the start, as when the camera was away.
 */
export class Recording {
  private window: TimeRange;
  private snapshot: Snapshot;
  // run is the load that serves the window. A newer one replaces it.
  private run: object | null = null;
  // loaded is the span of the samples served, or of the window while it loads.
  private loaded: TimeRange;
  private readonly stopInvalidations: destructor.Destructor;
  private readonly notifier = new sync.Notifier();

  constructor(
    private readonly props: RecordingProps,
    readonly key: channel.Key,
    window: StaticWindow,
    private readonly notify: () => void,
  ) {
    this.window = new TimeRange(window.timeRange);
    this.loaded = this.window;
    this.snapshot = this.create(LOADING);
    this.stopInvalidations = props.recordings.store.onInvalidate((ch, tr) => {
      if (ch != null && ch !== key) return;
      // An empty window still serves the picture at its start.
      const { start, end } = this.loaded;
      if (tr.end.after(start) && tr.start.beforeEq(end)) this.start();
    });
    this.start();
  }

  /** Replaces the window. An equal window does nothing. */
  update(window: StaticWindow): void {
    const next = new TimeRange(window.timeRange);
    if (next.equals(this.window)) return;
    this.window = next;
    this.start();
  }

  /**
   * @returns the samples of the window, and none of them until its read lands. The
   * snapshot stays the same object until a change.
   */
  value(): Snapshot {
    return this.snapshot;
  }

  /** Stops the read of the window. */
  close(): void {
    this.run = null;
    this.stopInvalidations();
    this.notifier.notify();
  }

  private create(crude: status.Crude, pieces: Piece[] = []): Snapshot {
    return {
      series: new MultiSeries(pieces.map(({ series }) => series)),
      time: new MultiSeries(pieces.map(({ time }) => time)),
      status: status.create(crude),
    };
  }

  private set(snapshot: Snapshot): void {
    this.snapshot = snapshot;
    this.notify();
  }

  private start(): void {
    const run = {};
    this.run = run;
    this.loaded = this.window;
    // Ends the wait of the load before.
    this.notifier.notify();
    this.set(this.create(LOADING));
    void this.load(run);
  }

  private async load(run: object): Promise<void> {
    const brk = createBreaker(this.notifier, this.props.breaker);
    while (this.run === run)
      try {
        const pieces = await this.read(run);
        if (this.run !== run) return;
        const first = pieces.at(0)?.time.at(0, true) as bigint | undefined;
        if (first != null && first < this.window.start.valueOf())
          this.loaded = new TimeRange(first, this.window.end);
        return this.set(this.create(SUCCESS, pieces));
      } catch (e) {
        if (this.run !== run) return;
        this.set(this.create(status.fromException(e, READ_FAILED)));
        if (isDefinitive(e) || UnsupportedError.matches(e)) return;
        if (!(await brk.wait())) return;
      }
  }

  // Reads back from the start of the window until it holds a keyframe.
  private async read(run: object): Promise<Piece[]> {
    const { recordings, readLatest } = this.props;
    const { store, reader } = recordings;
    const { start, end } = this.window;
    const pins = new Set<block.Block>();
    // Samples before the cut are at or before the start.
    const at = start.add(TimeSpan.NANOSECOND);
    let pieces: Piece[] = [];
    let bytes = 0;
    let span = LOOK_BACK;
    let to = TimeStamp.max(at, end);
    let from = at;
    try {
      while (this.run === run) {
        const level = store.rawLevel;
        const { start: next } = grid.tileRange({
          level,
          tile: block.rawTile(TimeStamp.max(from.sub(span), TimeStamp.ZERO), level),
        });
        from = next;
        const tr = new TimeRange(from, to);
        const blocks = grid.tiles(tr, level).map((i) => store.raw(this.key, i));
        store.repin(new Set(), new Set(blocks.filter((b) => !pins.has(b))));
        blocks.forEach((b) => pins.add(b));
        await reader.fill(tr, this.key);
        const earlier = blocks.flatMap((b) => this.piecesOf(b, tr));
        pieces = [...earlier, ...pieces];
        const held = decodable(pieces);
        const [i, k] = lastKeyframe(held, at);
        if (i !== -1) return [cut(held[i], k), ...held.slice(i + 1)];
        bytes += earlier.reduce((n, p) => n + p.series.byteLength.valueOf(), 0);
        if (bytes > BUDGET.valueOf() || !from.after(TimeStamp.ZERO)) return held;
        to = from;
        span = span.mult(2);
        if (earlier.some(({ time }) => BigInt(time.data[0]) < at.valueOf())) continue;
        // Nothing was recorded there, so the next read goes to the last sample before.
        const frame = await readLatest(
          [this.key],
          1,
          new TimeRange(TimeStamp.ZERO, from),
        );
        const last = frame.get(this.key).series.at(-1);
        if (last == null || last.length === 0) return held;
        const time = last.clock === this.key ? last : heldTime(frame, last);
        if (time == null) throw this.untimed();
        from = new TimeStamp(time.at(-1, true) as bigint).add(TimeSpan.NANOSECOND);
        to = from;
        span = LOOK_BACK;
      }
      return [];
    } finally {
      store.repin(pins, new Set());
    }
  }

  // Returns the samples of the block in tr with their times.
  private piecesOf(b: block.Raw, tr: TimeRange): Piece[] {
    const { store } = this.props.recordings;
    return b
      .seriesIn(tr, (clock) => store.findRaw(clock, b.tile))
      .map((series) => {
        checkType(this.key, series.dataType);
        const time =
          series.clock === this.key
            ? series
            : store.findRaw(series.clock, b.tile)?.stampsOf(series);
        if (time == null) throw this.untimed();
        return { series, time };
      })
      .filter(({ series }) => series.length > 0);
  }

  private untimed(): Error {
    return new UnexpectedError(`the video of channel ${this.key} has no times`);
  }
}

// Returns the piece and the position in it of the last keyframe before at, or -1 when
// no piece holds one.
const lastKeyframe = (pieces: Piece[], at: TimeStamp): [number, number] => {
  for (let i = pieces.length - 1; i >= 0; i--) {
    const { series, time } = pieces[i];
    const k = findKeyframe(series, "last", block.search(time, at.valueOf()));
    if (k !== -1) return [i, k];
  }
  return [-1, -1];
};
