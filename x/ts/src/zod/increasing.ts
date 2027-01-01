// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

/**
 * @returns a check for an array schema that adds an issue for each item after the first
 * whose value is not greater than the value of the item before it. valueOf returns the
 * compared value of an item. The issue paths at [index, key], or at [index] when key is
 * absent.
 */
export const increasing =
  <T, V extends number | bigint>(valueOf: (item: T) => V, key?: string) =>
  (ctx: z.core.ParsePayload<T[]>): void => {
    let prev: V | undefined;
    for (const [i, item] of ctx.value.entries()) {
      const curr = valueOf(item);
      const increases = prev == null || prev < curr;
      prev = curr;
      if (increases) continue;
      ctx.issues.push({
        continue: true,
        code: "custom",
        input: ctx.value,
        message: "must be greater than the item before it",
        path: key == null ? [i] : [i, key],
      });
    }
  };
