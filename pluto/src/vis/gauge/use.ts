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
import { gauge } from "@/vis/gauge/aether";

export const colorFallback = gauge.colorFallback;

type State = z.input<typeof gauge.Gauge.z>;

export interface UseProps
  extends Omit<State, "color" | "stale" | "received">, Partial<Pick<State, "color">> {
  aetherKey: string;
}

export interface UseReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
}

export const use = ({ aetherKey, level = "small", ...rest }: UseProps): UseReturn =>
  Aether.useControlled({
    aetherKey,
    type: gauge.Gauge.TYPE,
    schema: gauge.Gauge.z,
    props: { level, ...rest },
    select: ({ stale, received }) => ({ stale, received }),
  }).reported;
