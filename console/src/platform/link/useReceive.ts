// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useAsyncEffect, useSyncedRef } from "@synnaxlabs/lyra/hooks";

import { DEFAULT_DEPS, type Deps } from "@/platform/link/deps";

/**
 * useReceive calls handle with each link the app receives: the link it holds on load,
 * then every link opened while it runs. A held link whose handling a reload cut short
 * passes on again, so a link still waiting on the user survives the reload. handle
 * reports its own errors. Mount one per window: callers share one record, so a second
 * would miss the held link.
 */
export const useReceive = (
  handle: (urls: string[]) => void | Promise<void>,
  deps: Deps = DEFAULT_DEPS,
): void => {
  const handleRef = useSyncedRef(handle);
  const receive = async (urls: string[]): Promise<void> => {
    await handleRef.current(urls);
    deps.markHandled(urls);
  };

  useAsyncEffect(async (signal) => {
    const urls = await deps.getCurrentURLs();
    if (urls == null || signal.aborted) return;
    await receive(urls);
  }, []);

  useAsyncEffect(async () => await deps.onOpenURL((urls) => void receive(urls)), []);
};
