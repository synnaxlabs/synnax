// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";

import type { Channel } from "@/channel/client";
import type { Key, Payload } from "@/channel/types.gen";
import { query } from "@/query";
import type { resource } from "@/resource";
import type { status } from "@/status";

/** Reads in one request the channels that the calls of one window name. */
const READ_WINDOW = 10;

const CALCULATION: resource.Type = "calculation";

export interface OwnersConfig {
  /** The table of the channels. */
  channels: query.Table<Key, Channel>;
  /** The statuses, whose owners name the calculations. */
  statuses: status.Client;
  /** Retrieves the channels with their statuses, which passes them to learn. */
  read: (keys: Key[]) => Promise<void>;
  /** Receives the errors of the reads that no caller waits on. */
  onError: (error: Error) => void;
}

/**
 * Learns the calculation that owns the status of each calculated channel. A channel
 * does not name its calculation, so Owners learns it from the statuses that the Core
 * sends with the channel. A status of a calculation that Owners does not know makes it
 * read the cached calculated channels whose calculation it does not know.
 */
export class Owners {
  private readonly cfg: OwnersConfig;
  private readonly byChannel = new Map<Key, resource.ID>();
  private readonly byCalculation = new Map<string, Key>();
  /** Counts the calculated channels that entered the table with an unknown owner. */
  private entries = 0;
  /** The count at which each such channel entered, while its calculation is unknown. */
  private readonly entered = new Map<Key, number>();
  /**
   * The count at the last read for each calculation that the read did not find. A
   * later status of the calculation reads only the channels that entered after it.
   */
  private readonly unmapped = new Map<string, number>();
  /** The calculations whose read is in flight. */
  private readonly reading = new Set<string>();
  private readonly reads: scheduler.Batcher<Key[]>;

  constructor(cfg: OwnersConfig) {
    this.cfg = cfg;
    this.reads = new scheduler.Batcher<Key[]>({
      interval: READ_WINDOW,
      exec: async (entries) => {
        await cfg.read([...new Set(entries.flatMap(({ req }) => req))]);
        entries.forEach(({ resolve }) => resolve());
      },
    });
    cfg.channels.subscribe((event) => {
      const { key } = event;
      if (event.variant === "delete") this.forget(key);
      else if (!event.value.isCalculated) this.entered.delete(key);
      else if (!this.byChannel.has(key) && !this.entered.has(key))
        this.entered.set(key, ++this.entries);
    });
    // A trim drops a channel with no event.
    cfg.channels.hold({
      held: () => [],
      drop: (keys) => keys.forEach((key) => this.forget(key)),
    });
    cfg.statuses.store.subscribe((event) => {
      if (event.variant !== "set") return;
      const { owner } = event.value;
      if (owner?.type === CALCULATION && !this.byCalculation.has(owner.key))
        this.find(owner.key);
    });
  }

  /** @returns the calculation of the channel, or undefined when it is unknown. */
  of(key: Key): resource.ID | undefined {
    return this.byChannel.get(key);
  }

  /** @returns the known channels of the calculations with the given keys. */
  channelsOf(calculations: string[]): Key[] {
    return calculations.flatMap((c) => this.byCalculation.get(c) ?? []);
  }

  /**
   * Learns the calculation of each channel whose status the Core sent. Call it before
   * the statuses reach the cache, so their events find the channels.
   */
  learn(channels: Payload[]): void {
    for (const { key, status } of channels) {
      if (status?.owner?.type !== CALCULATION) continue;
      const owner = status.owner;
      const known = this.byChannel.get(key);
      if (known?.key === owner.key) continue;
      if (known != null) this.byCalculation.delete(known.key);
      this.byChannel.set(key, owner);
      this.byCalculation.set(owner.key, key);
      this.entered.delete(key);
      this.unmapped.delete(owner.key);
      // The status can reach the cache before Owners knows its channel.
      this.cfg.statuses.store.renotify(status.key);
    }
  }

  /**
   * Reads the channel with its status. Calls made in the same few milliseconds share
   * one request.
   */
  async read(key: Key): Promise<void> {
    await this.reads.enqueue([key]);
  }

  private find(calculation: string): void {
    if (this.reading.has(calculation)) return;
    const since = this.unmapped.get(calculation) ?? 0;
    const keys = [...this.entered].flatMap(([key, at]) => (at > since ? [key] : []));
    const at = this.entries;
    if (keys.length === 0) {
      this.unmapped.set(calculation, at);
      return;
    }
    this.reading.add(calculation);
    this.reads
      .enqueue(keys)
      .then(() => {
        if (!this.byCalculation.has(calculation)) this.unmapped.set(calculation, at);
      })
      .catch((exc: unknown) => {
        // The next status of the calculation reads again.
        if (query.isOffline(exc)) return;
        this.cfg.onError(
          new Error("failed to find the channel of a calculation", { cause: exc }),
        );
      })
      .finally(() => this.reading.delete(calculation));
  }

  private forget(key: Key): void {
    this.entered.delete(key);
    const known = this.byChannel.get(key);
    if (known == null) return;
    this.byChannel.delete(key);
    this.byCalculation.delete(known.key);
  }
}
