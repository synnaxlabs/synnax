// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";

/**
 * @returns the name of the channel's kind, or null for a channel that stores its data
 * against an index.
 */
export const resolveKindName = (ch: channel.Payload): string | null => {
  if (ch.isIndex) return "Index";
  if (channel.isCalculated(ch)) return "Calculated";
  if (ch.virtual) return "Virtual";
  return null;
};
