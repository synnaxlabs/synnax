// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, Synnax } from "@synnaxlabs/client";
import { type control, TimeStamp } from "@synnaxlabs/x";
import { afterEach } from "vitest";

/** Takes a channel for another writer. */
export type Hold = (
  key: channel.Key,
  config?: { authorities?: number; controlSubject?: Partial<control.Subject> },
) => Promise<framer.Writer>;

/**
 * Creates a function that holds a channel with a writer of its own. Each writer that a
 * case leaves open closes after the case.
 */
export const createHold = (client: Synnax): Hold => {
  const writers: framer.Writer[] = [];
  afterEach(async () => {
    await Promise.all(writers.splice(0).map(async (w) => await w.close()));
  });
  return async (key, config) => {
    const w = await client.openWriter({
      start: TimeStamp.now(),
      channels: [key],
      ...config,
    });
    writers.push(w);
    return w;
  };
};

/** Opens a writer on the Core, with the methods that `override` returns in place of
 * its own. */
export const openWrapped = async <O extends object>(
  client: Synnax,
  config: framer.WriterConfig,
  override: (w: framer.Writer) => O,
): Promise<framer.Writer> => {
  const w = await client.openWriter(config);
  return Object.assign(Object.create(w) as framer.Writer, {
    close: async () => await w.close(),
    ...override(w),
  });
};
