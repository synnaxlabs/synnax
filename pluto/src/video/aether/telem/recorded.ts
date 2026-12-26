// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AccessDeniedError, NotFoundError, ValidationError } from "@synnaxlabs/client";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

const POLL_PERIOD = TimeSpan.SECOND;
// Between two full reads, a poll reads only the newest time range.
const POLLS_PER_READ = 60;

export interface RecordedProps {
  /** Reads the time ranges in tr that the channel holds samples for. */
  read: (tr: TimeRange) => Promise<TimeRange[]>;
  /** Receives a call after each change of the ranges. */
  onChange: () => void;
  /** Receives each failed read, and null after one that lands. */
  onResult: (error: unknown) => void;
}

/**
 * The time ranges that a channel holds stored samples for, oldest first. It reads the
 * newest one each second while it is open, since it grows as the channel records.
 */
export class Recorded {
  ranges: TimeRange[] = [];
  private polls = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  // The polls of the last open, or null. A read that lands after them does nothing.
  private polling: object | null = null;

  constructor(private readonly props: RecordedProps) {}

  /** Starts or stops the reads. The ranges stay. */
  setOpen(open: boolean): void {
    if (open === (this.polling != null)) return;
    this.polling = open ? {} : null;
    if (this.timer != null) clearTimeout(this.timer);
    this.timer = null;
    this.polls = 0;
    if (this.polling != null) void this.poll(this.polling);
  }

  /** @returns the first range that ends after the time. */
  endingAfter(time: TimeStamp): TimeRange | undefined {
    return this.ranges.find((r) => r.end.after(time));
  }

  private async poll(polling: object): Promise<void> {
    const newest = this.polls % POLLS_PER_READ === 0 ? undefined : this.ranges.at(-1);
    let refused = false;
    try {
      const start = newest?.start ?? TimeStamp.ZERO;
      const read = await this.props.read(new TimeRange(start, TimeStamp.MAX));
      if (this.polling !== polling) return;
      this.polls++;
      this.set(newest == null ? read : [...this.ranges.slice(0, -1), ...read]);
      this.props.onResult(null);
    } catch (e) {
      if (this.polling !== polling) return;
      refused =
        AccessDeniedError.matches(e) ||
        NotFoundError.matches(e) ||
        ValidationError.matches(e);
      this.props.onResult(e);
    }
    if (!refused)
      this.timer = setTimeout(() => void this.poll(polling), POLL_PERIOD.milliseconds);
  }

  private set(ranges: TimeRange[]): void {
    const same =
      ranges.length === this.ranges.length &&
      ranges.every((r, i) => r.equals(this.ranges[i]));
    if (same) return;
    this.ranges = ranges;
    this.props.onChange();
  }
}
