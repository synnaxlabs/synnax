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
  DataType,
  isVideoKeyframe,
  MultiSeries,
  type Series,
  Size,
  sync,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnexpectedError, UnsupportedError } from "@/errors";
import type { ChannelRetriever } from "@/framer/adapter";
import { stamps as cacheStamps } from "@/framer/cache/stamps";
import { RECONNECTING, STREAMING, SUBSCRIBING } from "@/framer/cache/status";
import type { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { type Frame, heldTime } from "@/framer/frame";
import { createBreaker, isDefinitive } from "@/framer/retry";
import type { Snapshot } from "@/framer/subscription";
import { status } from "@/status";

// The most bytes that wait for a reader.
const MAX_UNREAD = Size.megabytes(16).valueOf();

export interface Props {
  openStreamer: cacheStreamer.HardenedOpener;
  retrieveChannels: ChannelRetriever;
  /** Retry behavior for a stream that fails. */
  breaker?: breaker.Config;
}

// Returns the index of the last keyframe of the series, or -1 when it has none.
const lastKeyframe = (series: Series): number => {
  let last = -1;
  let i = 0;
  for (const sample of series as Series<Uint8Array<ArrayBuffer>>) {
    if (isVideoKeyframe(sample)) last = i;
    i++;
  }
  return last;
};

// Returns the stamps of the series: those of its clock, or for a channel with no clock,
// that of the write.
const timeOf = (frame: Frame, series: Series): Series | undefined => {
  if (series.clock !== 0) return heldTime(frame, series);
  const stamps = new cacheStamps.Stamps();
  stamps.record(series);
  return stamps.timeOf(series.alignmentBounds);
};

const checkType = (key: channel.Key, dataType: DataType): void => {
  if (!dataType.equals(DataType.VIDEO))
    throw new UnsupportedError(
      `channel ${key} holds ${dataType.toString()}, not video`,
    );
};

/**
 * Serves each sample of one video channel once, in order. It has a stream of its own,
 * since the Core drops whole frames, and a heavy camera would cost other channels their
 * samples.
 */
export class Video {
  // unread holds the series that no value served, and times the stamps of each.
  private unread: Series[] = [];
  private times: (Series | undefined)[] = [];
  private missed = 0;
  // waiting is true from the start, and after each loss, until the next keyframe.
  private waiting = true;
  private status = status.create(SUBSCRIBING);
  // snapshot is the value last served, or null after a change.
  private snapshot: Snapshot | null = null;
  // abort belongs to the current stream, so the abort listener of a stream that failed
  // is collected with it.
  private abort = new AbortController();
  private closed = false;
  private readonly notifier = new sync.Notifier();

  constructor(
    private readonly props: Props,
    readonly key: channel.Key,
    private readonly notify: () => void,
  ) {
    void this.run();
  }

  /**
   * @returns the samples since the snapshot before. The snapshot stays the same object
   * until a change.
   */
  value(): Snapshot {
    if (this.snapshot != null) return this.snapshot;
    const { unread, times } = this;
    this.unread = [];
    this.times = [];
    this.snapshot = {
      series: new MultiSeries(unread),
      time: times.every((t) => t != null) ? new MultiSeries(times) : undefined,
      status: this.status,
      missed: this.missed,
    };
    return this.snapshot;
  }

  /** Closes the channel's stream. */
  close(): void {
    this.closed = true;
    this.abort.abort();
    this.notifier.notify();
  }

  private async run(): Promise<void> {
    const brk = createBreaker(this.notifier, this.props.breaker);
    while (!this.closed)
      try {
        this.abort = new AbortController();
        const [{ dataType }] = await this.props.retrieveChannels([this.key]);
        checkType(this.key, dataType);
        if (this.closed) return;
        const streamer = await this.props.openStreamer(
          { channels: [this.key], untimedKeys: [], throttleRate: 0 },
          {
            signal: this.abort.signal,
            onReopen: () => this.setStatus(STREAMING),
            onDrop: () => {
              this.lose();
              this.setStatus(RECONNECTING);
            },
            onMissed: () => this.lose(),
          },
        );
        brk.reset();
        this.setStatus(STREAMING);
        try {
          for await (const frame of streamer) this.push(frame);
        } finally {
          streamer.close();
        }
        if (!this.closed) throw new UnexpectedError("the video stream ended");
      } catch (e) {
        if (this.closed) return;
        if (!this.waiting) this.lose();
        this.setStatus(status.fromException(e, "Failed to stream channel"));
        // A new stream holds the same wrong type.
        if (isDefinitive(e) || UnsupportedError.matches(e)) return;
        if (!(await brk.wait())) return;
      }
  }

  private push(frame: Frame): void {
    for (let series of frame.get(this.key).series) {
      if (series.length === 0) continue;
      // The type of the channel can change while the stream is open.
      checkType(this.key, series.dataType);
      let time = timeOf(frame, series);
      const keyframe = lastKeyframe(series);
      if (keyframe === -1 && this.waiting) continue;
      // A reader that is behind goes on from the newest keyframe.
      if (keyframe !== -1 && (this.waiting || this.unread.length > 0)) {
        this.unread = [];
        this.times = [];
        this.waiting = false;
        series = series.slice(keyframe);
        time = time?.slice(keyframe);
      }
      this.unread.push(series);
      this.times.push(time);
      const size = this.unread.reduce((n, s) => n + s.byteLength.valueOf(), 0);
      if (size > MAX_UNREAD) this.lose();
      else this.change();
    }
  }

  // Drops the unread samples, and waits for a keyframe, since the samples after a loss
  // do not decode.
  private lose(): void {
    this.unread = [];
    this.times = [];
    this.waiting = true;
    this.missed++;
    this.change();
  }

  private setStatus(crude: status.Crude): void {
    this.status = status.create(crude);
    this.change();
  }

  private change(): void {
    this.snapshot = null;
    this.notify();
  }
}
