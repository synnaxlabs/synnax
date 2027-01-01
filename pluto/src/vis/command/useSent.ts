// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { useState } from "react";

import type { command } from "@/vis/command/aether";

interface Last<V> {
  key: string;
  /** The channels of the control when the value went out. */
  channels: string;
  /** The value that went out. */
  sent: V;
  /** The value as its channel holds it, which can round it. */
  value: V;
  sends: number;
  /** The values sent that the channel has yet to report, from first to last. */
  pending: V[];
  /** What the channel reported when last looked at. */
  reported: V | null;
  /** Whether another command followed it, or the device can no longer answer it. */
  over: boolean;
}

// follow returns what a new report of the command channel makes of the last value sent.
// The report of a send can be another value than the one sent, such as a rounded
// number. A report that no send explains is another command.
const follow = <V>(last: Last<V>, reported: V | null): Last<V> => {
  const next = { ...last, reported };
  if (reported == null) return next;
  const { sent, pending } = last;
  const index = pending.indexOf(reported);
  if (index >= 0) return { ...next, pending: pending.slice(index + 1) };
  if (pending.length > 1) return { ...next, pending: pending.slice(1) };
  if (pending.length === 1) return { ...next, value: reported, pending: [] };
  return reported === sent ? { ...next, value: sent } : { ...next, over: true };
};

export interface UseSentProps<V> {
  /** reported holds the newest value that each command channel reports, by its key. */
  reported: Record<string, V | null>;
  /** lost is true when another took control, which ends the wait for the value. */
  lost: boolean;
  /**
   * channels are those that the control sends to and reads. A change of one ends the
   * wait, because the value went out on the old ones.
   */
  channels: readonly channel.Key[];
}

export interface UseSentReturn<V> {
  sent: command.Sent<V>;
  /** record marks value as sent to the channel of key. */
  record: (key: string, value: V) => void;
  /** release ends the wait for the value, as when the control takes it back. */
  release: () => void;
}

/**
 * useSent returns the last value that a control sent, and whether it is still the
 * newest command on its channel. Only then can a device answer it.
 */
export const useSent = <V>({
  reported,
  lost,
  channels: keys,
}: UseSentProps<V>): UseSentReturn<V> => {
  const [stored, setLast] = useState<Last<V> | null>(null);
  const channels = keys.join();
  let last = stored;
  if (last != null) {
    const now = reported[last.key] ?? null;
    if (now !== last.reported) last = follow(last, now);
    if ((lost || last.channels !== channels) && !last.over)
      last = { ...last, over: true };
  }
  // A set during render, behind a guard, makes React retry before it commits.
  if (last !== stored) setLast(last);
  return {
    sent: {
      value: last?.value ?? null,
      sends: last?.sends ?? 0,
      waits: last != null && !last.over,
    },
    record: (key, value) => {
      const now = reported[key] ?? null;
      setLast((prev) => {
        const before = prev?.key === key ? prev.pending : [];
        // A channel that already holds the value has nothing new to report.
        const held = before.at(-1) ?? now;
        return {
          key,
          channels,
          sent: value,
          value,
          sends: (prev?.sends ?? 0) + 1,
          pending: held === value ? before : [...before, value],
          reported: now,
          over: false,
        };
      });
    },
    release: () => setLast((prev) => (prev == null ? null : { ...prev, over: true })),
  };
};
