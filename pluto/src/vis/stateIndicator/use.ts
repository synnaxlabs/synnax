// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { z } from "zod";

import { Aether } from "@/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";

export interface UseProps extends Pick<
  z.input<typeof stateIndicator.stateZ>,
  "source" | "options" | "stalenessTimeout"
> {
  aetherKey: string;
}

export interface UseReturn extends Pick<
  z.infer<typeof stateIndicator.stateZ>,
  "key" | "unmatched" | "stale" | "received"
> {}

export const use = ({ aetherKey, ...props }: UseProps): UseReturn =>
  Aether.useControlled({
    aetherKey,
    type: stateIndicator.StateIndicator.TYPE,
    schema: stateIndicator.stateZ,
    props,
    select: ({ key, unmatched, stale, received }) => ({
      key,
      unmatched,
      stale,
      received,
    }),
  }).reported;
