// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Channel } from "@synnaxlabs/pluto";

import { type Split, split } from "@/feature/channel/sources";

/** @returns the uses of the channel with the key by role, or null as they load. */
export const useSplitUses = (key: channel.Key): Split | null => {
  const uses = Channel.useResultMultiple({
    where: { key: { in: [key] } },
    includeUses: true,
  }).data?.[0]?.uses;
  return uses == null ? null : split(uses);
};
