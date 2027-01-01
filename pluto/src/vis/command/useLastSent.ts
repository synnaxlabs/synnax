// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useClock } from "@synnaxlabs/lyra/hooks";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { useEffect, useRef } from "react";

import type { command } from "@/vis/command/aether";
import { useSent } from "@/vis/command/useSent";

/** How long a sent value counts while its channel does not report it. */
const LIFETIME = TimeSpan.seconds(5);

interface Sent {
  value: number;
  at: TimeStamp;
}

export interface UseLastSentProps {
  /** reported holds the newest value that each command channel reports, by its key. */
  reported: Record<string, number | null>;
  /** lost is true when another took control, which ends every sent value. */
  lost: boolean;
}

export interface LastSent {
  /** record marks value as sent to the channel of key. */
  record: (key: string, value: number) => void;
  /**
   * get returns the newest known command on the channel of key: the value sent from
   * here until the channel reports it, or else the reported one. Call it on a press,
   * not in render, and never show the value as the state of a device.
   */
  get: (key: string) => number | null;
  /** sent is the last value of record, for the control to wait on. */
  sent: command.Sent<number>;
}

/**
 * useLastSent remembers what a control sent until its command channel reports it, so a
 * second press on a slow link knows about the first. A sent value that no report
 * confirms ends after 5 seconds.
 */
export const useLastSent = ({ reported, lost }: UseLastSentProps): LastSent => {
  const clock = useClock();
  const { sent, record } = useSent({ reported, lost });
  const sentRef = useRef(new Map<string, Sent>());
  const prevRef = useRef(reported);
  useEffect(() => {
    const prev = prevRef.current;
    prevRef.current = reported;
    // Only a new report counts: a channel can hold the sent value from before.
    for (const [key, value] of Object.entries(reported))
      if (value !== prev[key] && value === sentRef.current.get(key)?.value)
        sentRef.current.delete(key);
  }, [reported]);
  useEffect(() => {
    if (lost) sentRef.current.clear();
  }, [lost]);
  return {
    record: (key, value) => {
      sentRef.current.set(key, { value, at: clock() });
      record(key, value);
    },
    get: (key) => {
      const sent = sentRef.current.get(key);
      if (sent != null && clock().span(sent.at).lessThan(LIFETIME)) return sent.value;
      return reported[key] ?? null;
    },
    sent,
  };
};
