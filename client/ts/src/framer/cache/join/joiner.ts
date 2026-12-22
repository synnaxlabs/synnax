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
  map,
  sync,
  type TimeStamp,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { UnsupportedError } from "@/errors";
import type { Joins, Wait } from "@/framer/cache/join/join";
import { reader as cacheReader } from "@/framer/cache/reader";
import { NO_HISTORY, READ_FAILED } from "@/framer/cache/status";
import type { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { createBreaker, isDefinitive } from "@/framer/retry";
import { status } from "@/status";

export interface JoinerProps {
  joins: Joins;
  reader: cacheReader.Reader;
  streamer: cacheStreamer.Multiplexed;
  now: () => TimeStamp;
  /** Retry behavior for failed catch-up reads. */
  breaker?: breaker.Config;
}

// The catch-up reads of one clock's join.
interface Driver {
  abort: AbortController;
  running: boolean;
  handlers: Set<() => void>;
  // breaker backs off failed reads, and landings that fail to join a member.
  breaker: breaker.Breaker;
  // landed holds the members that landed at least once.
  landed: Set<channel.Key>;
  // rejected holds the members a definitive failure stopped until they leave.
  rejected: Set<channel.Key>;
  // members holds an abort per joined channel, which stops its wait when it leaves.
  members: Map<channel.Key, AbortController>;
}

// A channel's join, by the clock it joined, or null until a series names its clock.
interface Entry {
  ch: channel.Key;
  clock: number | null;
  landed: () => void;
}

/**
 * Catches the joins of {@link Joins} up with their streams. After the stream acks a
 * waiting member, whose frames carry the stamps of its clock, a catch-up read fetches
 * the member's open blocks, and the member lands. A member the Core rejects stops with
 * its error, and the rest of its join keeps going.
 */
export class Joiner {
  private readonly drivers = new Map<number, Driver>();
  // unclocked holds the joins that wait for a streamed series to name their clock.
  private readonly unclocked = new Set<Entry>();
  private readonly failures = new Map<channel.Key, status.Status>();
  private readonly notifier = new sync.Notifier();

  constructor(private readonly props: JoinerProps) {}

  /**
   * Joins the channel by its clock until the returned destructor runs. A channel with
   * no known clock passes null, and joins the clock of its first streamed series.
   * @param landed - Called after each catch-up read of the join lands.
   */
  join(
    ch: channel.Key,
    clock: number | null,
    landed: () => void,
  ): destructor.Destructor {
    const { joins } = this.props;
    const entry: Entry = { ch, clock, landed };
    joins.join(ch, clock);
    if (clock == null) {
      this.unclocked.add(entry);
      this.adopt();
    } else this.attach(entry, joins.clockOf(ch) ?? clock);
    if (entry.clock != null) this.wake([entry.clock]);
    let left = false;
    return () => {
      if (left) return;
      left = true;
      // A streamed series can name the clock before a wake gives the join its driver.
      this.adopt();
      this.unclocked.delete(entry);
      if (entry.clock == null) joins.leave(ch, null);
      else this.detach(entry, entry.clock);
    };
  }

  /** Runs the catch-up reads of the joins of the clocks. */
  wake(clocks: Iterable<number>): void {
    this.adopt();
    for (const clock of clocks) void this.run(clock);
  }

  // Gives each join that waited for its clock the driver of the clock a streamed series
  // named.
  private adopt(): void {
    this.unclocked.forEach((entry) => {
      const clock = this.props.joins.clockOf(entry.ch);
      if (clock == null) return;
      this.unclocked.delete(entry);
      this.attach(entry, clock);
    });
  }

  private attach(entry: Entry, clock: number): void {
    entry.clock = clock;
    const driver = map.getOrInsert(this.drivers, clock, (): Driver => ({
      abort: new AbortController(),
      running: false,
      handlers: new Set(),
      breaker: createBreaker(this.notifier, this.props.breaker),
      landed: new Set(),
      rejected: new Set(),
      members: new Map(),
    }));
    driver.handlers.add(entry.landed);
    if (!driver.members.has(entry.ch))
      driver.members.set(entry.ch, new AbortController());
  }

  private detach({ ch, landed }: Entry, clock: number): void {
    const { joins } = this.props;
    joins.leave(ch, clock);
    const driver = this.drivers.get(clock);
    if (driver == null) return;
    driver.handlers.delete(landed);
    if (!joins.has(ch)) {
      this.failures.delete(ch);
      driver.landed.delete(ch);
      driver.rejected.delete(ch);
      driver.members.get(ch)?.abort();
      driver.members.delete(ch);
    }
    if (driver.members.size > 0) return;
    driver.abort.abort();
    this.drivers.delete(clock);
  }

  /** @returns the status of the channel's last failed catch-up read, if any. */
  status(ch: channel.Key): status.Status | undefined {
    return this.failures.get(ch);
  }

  /** Stops every catch-up read. In-flight reads are dropped when they land. */
  close(): void {
    this.drivers.forEach((d) => d.abort.abort());
    this.drivers.clear();
    this.unclocked.clear();
    this.notifier.notify();
  }

  private async run(clock: number): Promise<void> {
    const driver = this.drivers.get(clock);
    if (driver == null || driver.running) return;
    driver.running = true;
    const { joins, reader, streamer, now } = this.props;
    const { signal } = driver.abort;
    let failed = false;
    try {
      for (;;) {
        const waits = joins.waiting(clock).filter((w) => !driver.rejected.has(w.key));
        const keys = waits.map((w) => w.key);
        if (keys.length === 0 || signal.aborted) return;
        // A member that waits again before it placed a sample failed to join. One that
        // placed a sample shows that the join works.
        const back = keys.filter((k) => driver.landed.has(k));
        if (failed || back.some((k) => joins.bounced(k))) {
          if (!(await driver.breaker.wait()) || signal.aborted) return;
        } else if (back.length > 0) driver.breaker.reset();
        // A member that leaves stops its own wait, so the rest of the join lands.
        const left = keys.map((k) => driver.members.get(k)?.signal);
        const releases: destructor.Destructor[] = [];
        const froms: number[] = [];
        try {
          const results = await Promise.allSettled(
            keys.map(async (k, i) => {
              const stop =
                left[i] == null ? signal : AbortSignal.any([signal, left[i]]);
              await streamer.waitAcked([k], stop);
              const from = joins.catchUpFrom(k, now().sub(cacheReader.COMMIT_MARGIN));
              froms[i] = from;
              releases.push(await reader.catchUp(k, from));
            }),
          );
          if (signal.aborted) return;
          const caught: Wait[] = [];
          const historyless: Wait[] = [];
          failed = false;
          results.forEach((r, i) => {
            const k = keys[i];
            if (left[i]?.aborted === true) return;
            if (r.status === "fulfilled") {
              this.failures.delete(k);
              caught.push({ ...waits[i], from: froms[i] });
            } else if (UnsupportedError.matches(r.reason)) {
              // The Core rejects a read of a calculation over virtual channels as
              // unsupported. They store no samples, so they join without
              // history.
              this.failures.set(k, status.create(NO_HISTORY));
              historyless.push(waits[i]);
            } else {
              this.failures.set(k, status.fromException(r.reason, READ_FAILED));
              if (isDefinitive(r.reason)) driver.rejected.add(k);
              else failed = true;
            }
          });
          joins.landed(clock, caught);
          joins.landed(clock, historyless, true);
          [...caught, ...historyless].forEach(({ key }) => driver.landed.add(key));
          driver.handlers.forEach((f) => f());
        } finally {
          releases.forEach((release) => release());
        }
      }
    } finally {
      driver.running = false;
    }
  }
}
