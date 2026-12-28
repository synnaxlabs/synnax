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
import { symbolNode } from "@/vis/symbolNode/aether";

export interface UseProps extends Pick<
  z.input<typeof symbolNode.stateZ>,
  "sources" | "sinks" | "stalenessTimeout"
> {
  aetherKey: string;
}

export interface UseReturn extends Pick<z.infer<typeof symbolNode.stateZ>, "readings"> {
  /** set writes value to the sink of key. */
  set: (key: string, value: number) => void;
}

/** @returns the reading of each source of a symbol node, and a write to its sinks. */
export const use = ({ aetherKey, ...props }: UseProps): UseReturn => {
  const { methods, reported } = Aether.useControlled({
    aetherKey,
    type: symbolNode.SymbolNode.TYPE,
    schema: symbolNode.stateZ,
    props,
    methods: symbolNode.methodsZ,
    select: ({ readings }) => readings,
  });
  return { set: methods.set, readings: reported };
};
