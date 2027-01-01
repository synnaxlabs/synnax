// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useState } from "react";

import type { command } from "@/vis/command/aether";

interface Last<V> {
  key: string;
  /** The value that went out. */
  sent: V;
  /** The value as its channel holds it, which can round it. */
  value: V;
  sends: number;
  /** The value sent just before it, while its channel had not reported that one. */
  before: V | null;
  /** What the channel reported when last looked at. */
  reported: V | null;
  /** Whether the channel has reported the value. */
  echoed: boolean;
  /** Whether another command followed it, or another took control. */
  over: boolean;
}

// follow returns what a new report of the command channel makes of the last value sent.
// The first report can be another value than the one sent, such as a rounded number.
// Any report after that is another command.
const follow = <V>(last: Last<V>, reported: V | null): Last<V> => {
  const next = { ...last, reported };
  if (reported == null) return next;
  if (reported === last.sent) return { ...next, value: last.sent, echoed: true };
  if (reported === last.before) return { ...next, before: null };
  if (last.echoed) return { ...next, over: true };
  return { ...next, value: reported, echoed: true };
};

export interface UseSentProps<V> {
  /** reported holds the newest value that each command channel reports, by its key. */
  reported: Record<string, V | null>;
  /** lost is true when another took control, which ends the wait for the value. */
  lost: boolean;
}

export interface UseSentReturn<V> {
  sent: command.Sent<V>;
  /** record marks value as sent to the channel of key. */
  record: (key: string, value: V) => void;
  /** release ends the wait for the value, as when the control takes it back. */
  release: () => void;
}

/**
 * useSent returns the last value that a control sent, and whether it is still the newest
 * command on its channel. Only then can a device answer it.
 */
export const useSent = <V>({ reported, lost }: UseSentProps<V>): UseSentReturn<V> => {
  const [stored, setLast] = useState<Last<V> | null>(null);
  let last = stored;
  if (last != null) {
    const now = reported[last.key] ?? null;
    if (now !== last.reported) last = follow(last, now);
    if (lost && !last.over) last = { ...last, over: true };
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
      setLast((prev) => ({
        key,
        sent: value,
        value,
        sends: (prev?.sends ?? 0) + 1,
        before: prev == null || prev.key !== key || prev.echoed ? null : prev.sent,
        reported: now,
        echoed: now === value,
        over: false,
      }));
    },
    release: () => setLast((prev) => (prev == null ? null : { ...prev, over: true })),
  };
};
