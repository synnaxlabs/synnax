// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler, TimeSpan, unique } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import { isConnectionError, UnexpectedError } from "@/errors";
import type { Frame } from "@/framer/frame";

export const DEFAULT_BATCH_DEBOUNCE = TimeSpan.milliseconds(50);

export interface SharedProps<Q> {
  /** @returns the id of a request. Requests with one id differ at most in channels. */
  id: (request: Q) => string;
  /** Reads the channels from the Core as the request asks. */
  read: (request: Q, keys: channel.Key[]) => Promise<Frame>;
  /**
   * True when the requests that share a read need one group size, as channels drawn as
   * a pair do. After a refusal, those that pass alone then share a read again.
   * @default false
   */
  paired?: boolean;
  /**
   * Window in which requests with one id merge into one read.
   * @default TimeSpan.milliseconds(50)
   */
  batchDebounce?: TimeSpan;
}

/**
 * Reads frames from the Core, where requests with one id share a read. When the Core
 * refuses a read of several requests, each one reads again alone and gets its own
 * result. In a paired reader only a request that fails alone does. The others share a
 * read again, or all reject with the error of the shared read when none fails alone.
 */
export class Shared<Q extends { keys: channel.Key[] }> {
  private readonly readRemote: SharedProps<Q>["read"];
  private readonly paired: boolean;
  private readonly batcher: scheduler.Batcher<Q, Frame>;
  private closed = false;

  constructor({
    id,
    read,
    paired = false,
    batchDebounce = DEFAULT_BATCH_DEBOUNCE,
  }: SharedProps<Q>) {
    this.readRemote = read;
    this.paired = paired;
    this.batcher = new scheduler.Batcher({
      interval: batchDebounce,
      exec: async (entries) => {
        const groups = Map.groupBy(entries, ({ req }) => id(req));
        await Promise.all([...groups.values()].map(async (g) => await this.fetch(g)));
      },
    });
  }

  /**
   * @returns a frame with the channels of the request. It can hold the channels of the
   * requests that shared the read.
   * @throws {UnexpectedError} if the reader is closed before the read lands.
   */
  async read(request: Q): Promise<Frame> {
    if (this.closed) throw new UnexpectedError("telemetry reader is closed");
    return await this.batcher.enqueue(request);
  }

  // Never throws: every outcome settles the entries, which share one id.
  private async fetch(entries: Array<scheduler.BatcherEntry<Q, Frame>>): Promise<void> {
    try {
      const frame = await this.load(entries);
      entries.forEach(({ resolve }) => resolve(frame));
    } catch (err) {
      const rejectAll = (): void => entries.forEach(({ reject }) => reject(err));
      const requests = [...Map.groupBy(entries, ({ req }) => req.keys.join()).values()];
      if (requests.length === 1 || isConnectionError(err)) return rejectAll();
      if (!this.paired) {
        await Promise.all(requests.map(async (r) => await this.fetch(r)));
        return;
      }
      const alone = await Promise.allSettled(
        requests.map(async (r) => await this.load(r)),
      );
      const passed = requests.filter((_, i) => alone[i].status === "fulfilled");
      // Each further read leaves out at least one request, so the reads always end.
      if (passed.length === requests.length) return rejectAll();
      alone.forEach((result, i) =>
        requests[i].forEach(({ resolve, reject }) => {
          if (result.status === "rejected") reject(result.reason);
          else if (passed.length === 1) resolve(result.value);
        }),
      );
      if (passed.length > 1 && !this.closed) await this.fetch(passed.flat());
    }
  }

  private async load(entries: Array<scheduler.BatcherEntry<Q, Frame>>): Promise<Frame> {
    const keys = unique.unique(entries.flatMap(({ req }) => req.keys));
    return await this.readRemote(entries[0].req, keys);
  }

  /**
   * Closes the reader, rejecting every pending read with an UnexpectedError. Frames
   * that arrive later are discarded.
   */
  close(): void {
    this.closed = true;
    this.batcher.close(new UnexpectedError("telemetry reader is closed"));
  }
}
