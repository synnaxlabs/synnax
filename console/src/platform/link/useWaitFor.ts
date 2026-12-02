// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { sync, type TimeSpan } from "@synnaxlabs/x";
import { useLayoutEffect, useRef } from "react";

/**
 * useWaitFor returns a function that resolves once met is true, so a link can outlive
 * the renders that meet its preconditions. A timeout rejects with timeoutMessage.
 */
export const useWaitFor = (
  met: boolean,
  timeout?: TimeSpan,
  timeoutMessage?: string,
): (() => Promise<void>) => {
  const metRef = useRef(met);
  const waitersRef = useRef<(() => void)[]>([]);
  useLayoutEffect(() => {
    metRef.current = met;
    if (!met) return;
    waitersRef.current.forEach((resolve) => resolve());
    waitersRef.current = [];
  }, [met]);
  return async (): Promise<void> => {
    if (metRef.current) return;
    let release: (() => void) | undefined;
    const released = new Promise<void>((resolve) => {
      release = resolve;
      waitersRef.current.push(resolve);
    });
    if (timeout == null) return await released;
    // A release clears every waiter, so only a timeout removes its own.
    await sync.withTimeout(released, timeout, () => {
      waitersRef.current = waitersRef.current.filter((w) => w !== release);
      return new Error(timeoutMessage);
    });
  };
};
