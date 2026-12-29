// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, query, type Synnax } from "@synnaxlabs/client";
import { observe } from "@synnaxlabs/x";
import { onTestFailed } from "vitest";

/**
 * Resolves once the client caches the named color in a state that passes. An edit view
 * sends an edit after a coalesce window, so the save time has no fixed bound.
 * @param client - A client other than the one that edits, with a live stream.
 * @param key - The key of the named color.
 * @param passes - Reports whether the stored color is the one to wait for.
 */
export const untilStored = async (
  client: Synnax,
  key: color.Key,
  passes: (stored: color.Named) => boolean,
): Promise<void> => {
  const live = client.colors.watch(key);
  // The wait has no timer, so a failure shows the stored color in the log.
  onTestFailed(() => {
    console.error(`last stored color: ${JSON.stringify(live.getCached())}`);
  });
  // A read is the only way back from an invalidated answer.
  const stop = live.onChange((stored, error) => {
    if (stored == null && error == null) live.retrieve().catch(console.error);
  });
  try {
    await live.retrieve();
    await observe.until(
      live,
      live.getCached,
      (stored) => query.isLive(stored) && passes(stored),
    );
  } finally {
    stop();
  }
};
