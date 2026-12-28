// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { scale } from "@synnaxlabs/client";

/** A channel of a task. Some kinds of channel take no scale. */
export interface Channel {
  key: string;
  scale?: scale.Key;
}

/** @returns the scale of each channel that has one. */
export const keysOf = (channels: Channel[]): scale.Key[] =>
  channels.flatMap((ch) => (ch.scale == null ? [] : [ch.scale]));
