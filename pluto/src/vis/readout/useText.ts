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
import type { command } from "@/vis/command/aether";
import { readout } from "@/vis/readout/aether";

export interface UseTextProps extends Omit<
  z.input<typeof readout.Text.z>,
  "stale" | "received" | "wait"
> {
  aetherKey: string;
}

export interface UseTextReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  /** What the control of the readout shows of the text that it sent. */
  wait: command.WaitPhase;
}

/**
 * useText draws the latest value of a string source into a box on the canvas. The
 * worker draws each sample, so a sample never re-renders the calling component.
 */
export const useText = ({ aetherKey, ...props }: UseTextProps): UseTextReturn =>
  Aether.useControlled({
    aetherKey,
    type: readout.Text.TYPE,
    schema: readout.Text.z,
    props,
    select: ({ stale, received, wait }) => ({ stale, received, wait }),
  }).reported;
