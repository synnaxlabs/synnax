// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { breaker } from "@synnaxlabs/x";

import { framer } from "@/framer";
import type { streamer } from "@/framer/cache/streamer";
import type { SyntheticCore } from "@/testutil";

/** @returns an opener of hardened streams from the Core, as a feed gives its cache. */
export const createOpener =
  (core: SyntheticCore, breaker: breaker.Config): streamer.HardenedOpener =>
  async (config, { onReopen, onDrop, onMissed, signal }) => {
    const hardened = new framer.HardenedStreamer(
      async (c) => core.openStreamer(c),
      { ...config, onMissed },
      { breaker, onReopen, onDrop, onRetry: () => {} },
    );
    signal.addEventListener("abort", () => hardened.close());
    await hardened.start();
    return hardened;
  };

/** @returns the alignment of the sample at the index of the number. */
export const alignmentOf = (number: number | bigint, index: number): bigint =>
  (BigInt(number) << 32n) | BigInt(index);
