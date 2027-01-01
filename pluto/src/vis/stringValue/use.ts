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
import type { command } from "@/vis/command/aether";
import { stringValue } from "@/vis/stringValue/aether";

export interface UseProps extends Omit<
  z.input<typeof stringValue.stateZ>,
  "stale" | "received" | "wait"
> {
  aetherKey: string;
}

export interface UseReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  /** What the control of the value shows of the text that it sent. */
  wait: command.WaitPhase;
}

/**
 * use draws the latest value of a string source into a box on the canvas. The worker
 * draws each sample, so a sample never re-renders the calling component.
 */
export const use = ({ aetherKey, ...props }: UseProps): UseReturn =>
  Aether.useControlled({
    aetherKey,
    type: stringValue.StringValue.TYPE,
    schema: stringValue.stateZ,
    props,
    select: ({ stale, received, wait }) => ({ stale, received, wait }),
  }).reported;
