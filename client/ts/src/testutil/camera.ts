// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, Series, TimeRange, TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { addTime } from "@/framer/testutil";
import type { SyntheticCore } from "@/testutil/core";

const CLOCK = 9002;

interface Picture {
  time: TimeStamp;
  alignment: bigint;
  sample: Uint8Array<ArrayBuffer>;
}

/**
 * A recording of one video channel in memory. Its feed reads it as the Core serves it:
 * a series for each stretch of alignments that follow each other, with its time.
 */
export class SyntheticCamera {
  /** The video channel. */
  readonly key: channel.Key = 9001;
  pictures: Picture[] = [];
  /** The time range of each read. */
  readonly reads: TimeRange[] = [];
  /** The count of reads of the newest samples. */
  lookups = 0;
  /** What each read rejects with, or null. */
  failure: Error | null = null;
  dataType = DataType.VIDEO;
  private domain = 0n;

  /** Records the samples from the time, in a new domain. */
  record(
    start: TimeStamp,
    samples: Uint8Array<ArrayBuffer>[],
    period: TimeSpan = TimeSpan.milliseconds(100),
  ): void {
    this.domain++;
    samples.forEach((sample, i) =>
      this.pictures.push({
        time: start.add(period.mult(i)),
        alignment: (this.domain << 32n) + BigInt(i),
        sample,
      }),
    );
  }

  /** Records the samples after the newest one, in its domain. */
  extend(
    samples: Uint8Array<ArrayBuffer>[],
    period: TimeSpan = TimeSpan.milliseconds(100),
  ): void {
    samples.forEach((sample) => {
      const { time, alignment } = this.pictures.at(-1)!;
      this.pictures.push({
        time: time.add(period),
        alignment: alignment + 1n,
        sample,
      });
    });
  }

  /** Deletes the samples in the time range. */
  delete(tr: TimeRange): void {
    this.pictures = this.pictures.filter(({ time }) => !tr.contains(time));
  }

  /** @returns the time ranges in tr that hold samples. */
  timeRanges(tr: TimeRange = TimeRange.MAX): TimeRange[] {
    return this.stretches(tr).map(spanOf);
  }

  /** Opens a feed of the core that reads the camera, unless props replace a read. */
  openFeed(core: SyntheticCore, props: Partial<framer.FeedProps> = {}): framer.Feed {
    return core.openFeed({
      removalDelay: TimeSpan.ZERO,
      batchDebounce: TimeSpan.ZERO,
      breaker: { baseInterval: TimeSpan.milliseconds(10) },
      readRemote: async (tr) => this.read(tr),
      readLatest: async (_, count, tr) => this.readLatest(count, tr),
      retrieveChannels: async (lookups) => {
        if (lookups.every((l) => l !== this.key))
          return await core.retrieveChannels(lookups);
        return [
          channel.payloadZ.parse({
            key: this.key,
            name: "camera",
            dataType: DataType.VIDEO,
          }),
        ];
      },
      ...props,
    });
  }

  private read(tr: TimeRange): framer.Frame {
    this.reads.push(tr);
    if (this.failure != null) throw this.failure;
    return this.frame(this.stretches(tr));
  }

  private readLatest(count: number, tr: TimeRange = TimeRange.MAX): framer.Frame {
    this.lookups++;
    if (this.failure != null) throw this.failure;
    const newest = this.pictures.filter(({ time }) => tr.contains(time)).at(-count);
    if (newest == null) return new framer.Frame();
    return this.frame(this.stretches(new TimeRange(newest.time, tr.end)));
  }

  private stretches(tr: TimeRange): Picture[][] {
    const out: Picture[][] = [];
    this.pictures
      .filter(({ time }) => tr.contains(time))
      .forEach((p) => {
        const last = out.at(-1);
        if (last?.at(-1)?.alignment === p.alignment - 1n) last.push(p);
        else out.push([p]);
      });
    return out;
  }

  private frame(stretches: Picture[][]): framer.Frame {
    const frame = new framer.Frame();
    stretches.forEach((stretch) => {
      const shared = {
        alignment: mustAt(stretch, 0).alignment,
        clock: CLOCK,
        timeRange: spanOf(stretch),
      };
      frame.push(
        this.key,
        new Series({
          data: stretch.map(({ sample }) => sample),
          dataType: this.dataType,
          ...shared,
        }),
      );
      addTime(
        frame,
        new Series({
          data: stretch.map(({ time }) => time),
          dataType: DataType.TIMESTAMP,
          ...shared,
        }),
      );
    });
    return frame;
  }
}

const spanOf = (stretch: Picture[]): TimeRange =>
  new TimeRange(mustAt(stretch, 0).time, stretch.at(-1)!.time.add(TimeSpan.NANOSECOND));
