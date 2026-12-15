// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Operation } from "@/calculation/types.gen";
import type { channel } from "@/channel";

/**
 * Returns the operations of a calculation that match the operations of its channel. A
 * none operation has no match and is dropped, and a reset channel of 0 is absent.
 */
export const fromChannelOperations = (ops: channel.Operation[]): Operation[] =>
  ops.flatMap((op): Operation[] => {
    if (op.type === "none") return [];
    if (op.type === "derivative") return [{ type: "derivative" }];
    const { type, duration, resetChannel } = op;
    if (resetChannel === 0) return [{ type, duration }];
    return [{ type, duration, reset: resetChannel }];
  });
