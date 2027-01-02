// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { Aether } from "@/aether";
import { level } from "@/vis/level/aether";

export interface UseProps extends Omit<
  z.input<typeof level.Level.z>,
  "stale" | "received"
> {
  aetherKey: string;
}

export interface UseReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
}

export const use = ({ aetherKey, ...props }: UseProps): UseReturn =>
  Aether.useControlled({
    aetherKey,
    type: level.Level.TYPE,
    schema: level.Level.z,
    props,
    select: ({ stale, received }) => ({ stale, received }),
  }).reported;
