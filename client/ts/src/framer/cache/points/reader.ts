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
  type Aggregation,
  scheduler,
  type Series,
  sync,
  type TimeRange,
  TimeSpan,
  unique,
} from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { isConnectionError, UnexpectedError } from "@/errors";
import { reader } from "@/framer/cache/reader";
import { heldTime } from "@/framer/frame";

/** A read of one channel over a time range, reduced to about pointLimit points. */
export interface Request {
  key: channel.Key;
  range: TimeRange;
  pointLimit: number;
  aggregation: Aggregation;
}

/** One series of a read, with its time where the read brought one. */
export interface Read {
  series: Series;
  time?: Series;
}

type Entry = scheduler.BatcherEntry<Request, Read[]>;

const requestKey = ({ range, pointLimit, aggregation }: Request): string =>
  `${range.start.valueOf()}/${range.end.valueOf()}/${pointLimit}/${aggregation}`;

export interface ReaderProps {
  /** Reads reduced ranges from the Core. */
  readRemote: reader.Remote;
  /**
   * Window in which reads of one range and reduction merge into one request.
   * @default TimeSpan.milliseconds(50)
   */
  batchDebounce?: TimeSpan;
  /**
   * Deadline for a single remote fetch.
   * @default TimeSpan.seconds(30)
   */
  fetchTimeout?: TimeSpan;
}

/** Reads reduced ranges of channels, where channels that ask for one range share it. */
export class Reader {
  private readonly batcher: scheduler.Batcher<Request, Read[]>;
  private readonly readRemote: reader.Remote;
  private readonly fetchTimeout: TimeSpan;

  constructor({
    readRemote,
    batchDebounce = reader.DEFAULT_BATCH_DEBOUNCE,
    fetchTimeout = TimeSpan.seconds(30),
  }: ReaderProps) {
    this.readRemote = readRemote;
    this.fetchTimeout = fetchTimeout;
    this.batcher = new scheduler.Batcher({
      interval: batchDebounce,
      exec: async (entries) => {
        const groups = Map.groupBy(entries, ({ req }) => requestKey(req));
        await Promise.all([...groups.values()].map(async (g) => await this.fetch(g)));
      },
    });
  }

  /**
   * Reads the channel over the range.
   * @throws {UnexpectedError} if the reader is closed while the read is pending.
   * @throws {Unreachable} if the fetch exceeds the fetch timeout.
   */
  async read(request: Request): Promise<Read[]> {
    return await this.batcher.enqueue(request);
  }

  // Never throws: every outcome settles the entries, which share a range and reduction.
  private async fetch(entries: Entry[]): Promise<void> {
    const { range, pointLimit, aggregation } = entries[0].req;
    const keys = unique.unique(entries.map(({ req }) => req.key));
    try {
      const frame = await sync.withTimeout(
        this.readRemote(range, keys, { variant: "limit", aggregation, pointLimit }),
        this.fetchTimeout,
        () =>
          new Unreachable({
            message: `read of ${range.toString()} timed out after ${this.fetchTimeout.toString()}`,
          }),
      );
      entries.forEach(({ req, resolve }) =>
        resolve(
          frame
            .get(req.key)
            .series.map((s) => ({ series: s, time: heldTime(frame, s) })),
        ),
      );
    } catch (e) {
      // One channel's error fails a read of several, so each reads again alone.
      if (keys.length > 1 && !isConnectionError(e)) {
        const byKey = Map.groupBy(entries, ({ req }) => req.key);
        await Promise.all([...byKey.values()].map(async (g) => await this.fetch(g)));
      } else entries.forEach(({ reject }) => reject(e));
    }
  }

  /** Closes the reader, rejecting every pending read with an UnexpectedError. */
  close(): void {
    this.batcher.close(new UnexpectedError("points reader is closed"));
  }
}
