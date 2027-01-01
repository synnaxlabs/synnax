// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useInitializerRef } from "@synnaxlabs/lyra/hooks";
import { useEffect, useState } from "react";

import { command } from "@/vis/command/aether";

export interface UseWaitProps<V> {
  /** sent is the value that the control sent last. */
  sent: command.Sent<V>;
  /** reports is true when the control reads what its device reports. */
  reports: boolean;
  /** reported is the value that the device reports, or null while nobody knows it. */
  reported: V | null;
}

/**
 * useWait returns what a control shows of the value that it sent last. Use it for a
 * state that React holds. A value that the canvas draws waits in the worker.
 */
export const useWait = <V extends number | string>({
  sent: { value, sends, waits },
  reports,
  reported,
}: UseWaitProps<V>): command.WaitPhase => {
  const [phase, setPhase] = useState<command.WaitPhase>("idle");
  const waitRef = useInitializerRef(() => {
    const wait = new command.Wait<V>(() => setPhase(wait.phase));
    return wait;
  });
  useEffect(() => {
    waitRef.current.update({ value, sends, waits: waits && reports }, reported);
  }, [waitRef, value, sends, waits, reports, reported]);
  useEffect(() => () => waitRef.current.stop(), [waitRef]);
  return phase;
};
