// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, scale } from "@synnaxlabs/client";

/** The channels that an input of a read task writes. */
export interface ReadBinding {
  channel?: channel.Key;
  /** Absent on an input that does not save its raw readings, or cannot. */
  raw?: scale.RawReadings;
}

/** @returns a copy of an input that takes new channels at the next deploy. */
export const unbindRead = <B extends ReadBinding>(binding: B): B => ({
  ...binding,
  channel: 0,
  ...(binding.raw != null && { raw: { channel: 0 } }),
});
