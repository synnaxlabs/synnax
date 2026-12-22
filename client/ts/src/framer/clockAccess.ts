// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@/channel";
import { AccessDeniedError } from "@/errors";

/**
 * Asks the Core to read a clock.
 * @throws {AccessDeniedError} if the caller may not read it.
 */
export type ClockReader = (clock: channel.Key) => Promise<void>;

/**
 * Tells a time that the caller may not read from one that a frame lacks for another
 * reason, such as a stamp that comes in a later frame. It asks the Core at most once
 * for each clock.
 */
export class ClockAccess {
  private readonly read: ClockReader;
  private readonly names: Map<channel.Key, channel.Name>;
  // The clocks that need no question: the Core got one, or the caller reads them.
  private readonly asked: Set<channel.Key>;
  private readonly refused = new Set<channel.Key>();

  /** @param channels - the channels that the caller reads. */
  constructor(read: ClockReader, channels: channel.Payload[]) {
    this.read = read;
    this.names = new Map(channels.map(({ key, name }) => [key, name]));
    this.asked = new Set(this.names.keys());
  }

  /** @returns the name of a channel that the caller reads. */
  nameOf(key: channel.Key): channel.Name | undefined {
    return this.names.get(key);
  }

  /** Asks the Core whether the caller may read the clock. Never throws. */
  async ask(clock: channel.Key): Promise<void> {
    if (this.asked.has(clock)) return;
    this.asked.add(clock);
    try {
      await this.read(clock);
    } catch (e) {
      // Only a refusal explains a missing time.
      if (AccessDeniedError.matches(e)) this.refused.add(clock);
    }
  }

  /**
   * @returns true when the Core refused the caller a read of the clock. The first call
   * for a clock starts the question and does not wait for its answer.
   */
  denies(clock: channel.Key): boolean {
    void this.ask(clock);
    return this.refused.has(clock);
  }
}
