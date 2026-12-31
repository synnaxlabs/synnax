// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { optional } from "@synnaxlabs/x";

import { Aether } from "@/aether";
import { line } from "@/vis/line/aether";

export type Loss = line.Loss;
export type Lost = line.Lost;

export interface UseProps
  extends
    optional.Optional<Omit<line.State, "key" | "lost">, "strokeWidth">,
    Aether.ComponentProps {}

const selectLost = ({ lost }: line.ParsedState): Lost => lost;

/** Draws a line in its plot. @returns what the line lost. */
export const use = ({ aetherKey, ...props }: UseProps): Lost =>
  Aether.useControlled({
    aetherKey,
    type: line.Line.TYPE,
    schema: line.stateZ,
    props,
    select: selectLost,
  }).reported;
