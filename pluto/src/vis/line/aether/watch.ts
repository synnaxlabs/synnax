// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import type { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { staleness } from "@/vis/staleness/aether";

/**
 * How a channel lost its data: it stopped sending, it never sent, its samples could not
 * load, or the Core does not hold it.
 */
export const lossZ = z.enum(["stale", "missing", "unreadable", "deleted"]);
export type Loss = z.infer<typeof lossZ>;

// The network can hold a read for a minute, and the answer cannot wait for that.
const LONGEST_WAIT = TimeSpan.seconds(5).nanoseconds;

const isQuiet = (end: TimeStamp, now: TimeStamp, timeout: number): boolean =>
  now.valueOf() - end.valueOf() >= BigInt(Math.round(timeout));

/**
 * Watch tells whether a channel that a line draws lost its data. A quiet channel is
 * lost by its own pace, so only a channel that goes quiet has its stamps read.
 */
export class Watch {
  /** The last answer of check. */
  loss: Loss | null = null;
  // asked is true while spacing can hold a subscription.
  private asked = false;
  // The time from which the source of the line or its stamps load.
  private waiting: TimeStamp | null = null;

  constructor(readonly spacing: telem.MemoizedSource<number>) {}

  /**
   * @returns how the channel lost its data at now, from what its source serves. Call it
   * only while the source can take new samples, and close the watch after that.
   */
  check(served: telem.Result<unknown>, now: TimeStamp): Loss | null {
    this.loss = this.find(served, now);
    return this.loss;
  }

  /** Drops the last answer and stops reading the stamps, until the next check. */
  close(): void {
    this.loss = null;
    this.waiting = null;
    if (!this.asked) return;
    this.asked = false;
    this.spacing.cleanup();
  }

  private find({ status, end }: telem.Result<unknown>, now: TimeStamp): Loss | null {
    if (status === telem.DELETED_STATUS) {
      this.close();
      return "deleted";
    }
    if (end != null && !isQuiet(end, now, staleness.DEFAULT_TIMEOUT)) {
      this.rest();
      return null;
    }
    const isLoading = status.variant === "loading";
    if (end == null && isLoading) return null;
    if (end == null && status.variant === "error") return "unreadable";
    // A source first serves the samples that the client holds, which can be old.
    if (isLoading && this.waits(now)) return this.loss;
    this.asked = true;
    const { data, status: read, end: newest = end } = this.spacing.value();
    const isReading = read.variant === "loading";
    if (isReading && this.waits(now)) return this.loss;
    if (!isLoading && !isReading) this.waiting = null;
    if (newest == null)
      return isReading || read.variant === "error" ? "unreadable" : "missing";
    const last = end == null ? newest : TimeStamp.max(end, newest);
    return isQuiet(last, now, staleness.timeoutOf(data)) ? "stale" : null;
  }

  private waits(now: TimeStamp): boolean {
    this.waiting ??= now;
    return !isQuiet(this.waiting, now, LONGEST_WAIT);
  }

  // Stops reading the stamps of a channel that sends again, unless it sends so rarely
  // that the next sample would need them.
  private rest(): void {
    this.waiting = null;
    if (!this.asked) return;
    const { data, status } = this.spacing.value();
    if (status.variant === "loading") return;
    if (staleness.timeoutOf(data) === staleness.DEFAULT_TIMEOUT) this.close();
  }
}

/**
 * Creates a watch on the source of spec, reusing prev when it already covers that
 * source. The watch of a new source knows nothing of the one before it.
 */
export const useWatch = (
  ctx: aether.Context,
  spec: telem.NumberSourceSpec | undefined,
  prev: Watch | undefined,
): Watch | undefined => {
  if (spec == null) {
    prev?.close();
    return undefined;
  }
  const spacing = telem.useSource<number>(ctx, spec, prev?.spacing);
  return prev?.spacing === spacing ? prev : new Watch(spacing);
};
